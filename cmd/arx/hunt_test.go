package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/arxoial/arxoial/internal/store"
)

func setupHuntStore(t *testing.T, tc *testCLI) {
	t.Helper()
	tc.writeDotEnv(t, allRequiredDotEnv)
	if _, _, err := tc.run(t, "init", "--json"); err != nil {
		t.Fatalf("init error = %v", err)
	}
}

func TestHuntGeoJSONAndExportMap(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	setupHuntStore(t, tc)

	var overpassData string
	geoServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/geocoding/") {
			if got := r.URL.Query().Get("key"); got != "map_test" {
				t.Errorf("MapTiler key = %q, want map_test", got)
			}
			if got := r.URL.Query().Get("country"); got != "in" {
				t.Errorf("MapTiler country = %q, want in", got)
			}
			_, _ = io.WriteString(w, `{"features":[{"bbox":[73.98,15.58,74.02,15.62]}]}`)
			return
		}
		if r.URL.Path == "/api/interpreter" {
			body, _ := io.ReadAll(r.Body)
			// data is url-encoded
			values := strings.SplitN(string(body), "data=", 2)
			if len(values) == 2 {
				overpassData = values[1]
			}
			_, _ = io.WriteString(w, `{"elements":[
				{"type":"node","id":1,"lat":15.601,"lon":73.991,"tags":{"name":"Ink Tattoo Studio","shop":"tattoo","phone":"+91 98765 43210"}},
				{"type":"node","id":2,"lat":15.602,"lon":73.992,"tags":{"name":"Goa Cafe","amenity":"cafe","website":"https://goacafe.example","contact:instagram":"@goacafe"}}
			]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer geoServer.Close()
	tc.app.MapTilerBaseURL = geoServer.URL
	tc.app.OverpassURL = geoServer.URL + "/api/interpreter"

	mapFile := filepath.Join(tc.cwd, "leads_map.html")
	stdout, stderr, err := tc.run(t, "hunt",
		"--arena", "1",
		"--city", "Assagao, Goa",
		"--niche", "tattoo",
		"--limit", "5",
		"--source", "geo",
		"--export-map", mapFile,
		"--json",
	)
	if err != nil {
		t.Fatalf("hunt geo --json error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	var result huntResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("hunt --json invalid JSON: %v\n%s", err, stdout)
	}
	if result.Arena != 1 || result.Source != "geo" || result.City != "Assagao, Goa" || result.Niche != "tattoo" {
		t.Errorf("result metadata = %+v", result)
	}
	if result.Count != 2 || len(result.Leads) != 2 {
		t.Fatalf("Count/Leads = %d/%d, want 2/2", result.Count, len(result.Leads))
	}
	if result.Leads[0].Name != "Ink Tattoo Studio" {
		t.Errorf("first lead = %q, want Ink Tattoo Studio", result.Leads[0].Name)
	}
	if result.CreditsUsed != 0 {
		t.Errorf("CreditsUsed = %d, want 0", result.CreditsUsed)
	}
	if result.BBox == nil || len(*result.BBox) != 4 {
		t.Fatalf("BBox = %v, want 4 values", result.BBox)
	}
	if got := *result.BBox; got[0] != 15.58 || got[1] != 73.98 || got[2] != 15.62 || got[3] != 74.02 {
		t.Errorf("BBox = %v, want [15.58 73.98 15.62 74.02]", got)
	}
	if result.MapFile != mapFile {
		t.Errorf("MapFile = %q, want %q", result.MapFile, mapFile)
	}
	if overpassData == "" {
		t.Error("Overpass request data not seen")
	}
	if !strings.Contains(stdout, `"leads": [`) {
		t.Errorf("JSON should contain leads array:\n%s", stdout)
	}

	html, err := os.ReadFile(mapFile)
	if err != nil {
		t.Fatalf("reading exported map: %v", err)
	}
	if !strings.Contains(string(html), "Ink Tattoo Studio") || !strings.Contains(string(html), "maplibre-gl") {
		t.Errorf("exported map missing lead or MapLibre GL JS")
	}

	st, err := store.Open(context.Background(), filepath.Join(tc.homeDir, ".arxoial", "arxoial.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	counts, err := st.CountLeadsByStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if counts[store.StatusHunted] != 2 {
		t.Errorf("stored HUNTED = %d, want 2", counts[store.StatusHunted])
	}
	used, err := st.CreditsUsed(context.Background(), store.ProviderContextDev, store.MonthKey(fixedNow))
	if err != nil {
		t.Fatal(err)
	}
	if used != 0 {
		t.Errorf("geo hunt charged Context.dev credits: %d", used)
	}
}

func TestHuntWebJSONAndCreditBudget(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	setupHuntStore(t, tc)

	var calls atomic.Int32
	webServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/search" {
			t.Errorf("path = %q, want /search", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer ctx_test" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		var body struct {
			Query string `json:"query"`
			Index struct {
				ID string `json:"id"`
			} `json:"index"`
			Limit int `json:"limit"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if !strings.Contains(body.Query, "SaaS") || !strings.Contains(body.Query, "Bangalore") {
			t.Errorf("query = %q, want niche and city", body.Query)
		}
		if body.Index.ID != "web" || body.Limit != 5 {
			t.Errorf("body = %+v, want web index and limit 5", body)
		}
		_, _ = io.WriteString(w, `{
			"results": [
				{"url": "https://acme.example/pricing", "title": "Acme SaaS | Pricing", "description": "Indian SaaS pricing page"},
				{"url": "https://acme.example/pricing/", "title": "Acme duplicate", "description": "dup"}
			],
			"key_metadata": {"credits_consumed": 1, "credits_remaining": 949}
		}`)
	}))
	defer webServer.Close()
	tc.app.ContextDevBaseURL = webServer.URL

	stdout, stderr, err := tc.run(t, "hunt",
		"--arena", "3",
		"--city", "Bangalore",
		"--niche", "SaaS",
		"--limit", "5",
		"--source", "web",
		"--json",
	)
	if err != nil {
		t.Fatalf("hunt web --json error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	var result huntResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	if result.Arena != 3 || result.Source != "web" || result.Count != 1 || result.Deduplicated != 1 {
		t.Errorf("result = %+v, want arena3 web count1 dedup1", result)
	}
	if result.CreditsUsed != 1 || result.CreditsRemaining != 949 || result.CreditCap != 950 {
		t.Errorf("credits = %d/%d cap %d, want 1/949 cap 950", result.CreditsUsed, result.CreditsRemaining, result.CreditCap)
	}
	if len(result.Leads) != 1 || result.Leads[0].Name != "Acme SaaS" {
		t.Errorf("leads = %+v", result.Leads)
	}
	if result.Leads[0].Status != store.StatusHunted || result.Leads[0].Source != "web" {
		t.Errorf("lead status/source = %+v", result.Leads[0])
	}
	if calls.Load() != 1 {
		t.Errorf("Context.dev calls = %d, want 1", calls.Load())
	}

	st, err := store.Open(context.Background(), filepath.Join(tc.homeDir, ".arxoial", "arxoial.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	used, err := st.CreditsUsed(context.Background(), store.ProviderContextDev, store.MonthKey(fixedNow))
	if err != nil {
		t.Fatal(err)
	}
	if used != 1 {
		t.Errorf("ledger used = %d, want 1", used)
	}
}

func TestHuntWebBudgetExceededAbortsCLI(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	setupHuntStore(t, tc)
	tc.env["ARX_CONTEXT_DEV_MONTHLY_CREDIT_CAP"] = "950"

	st, err := store.Open(context.Background(), filepath.Join(tc.homeDir, ".arxoial", "arxoial.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddCreditUsage(context.Background(), store.ProviderContextDev, "seed", 950, store.MonthKey(fixedNow)); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("Context.dev called after budget exhausted")
	}))
	defer server.Close()
	tc.app.ContextDevBaseURL = server.URL

	stdout, _, err := tc.run(t, "hunt", "--arena", "2", "--city", "Goa", "--niche", "bakery", "--limit", "10", "--source", "web", "--json")
	if err == nil {
		t.Fatal("hunt --json error = nil, want budget exceeded")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "budget") && !strings.Contains(strings.ToLower(err.Error()), "credit") {
		t.Errorf("error = %v, want budget/credit message", err)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty on error", stdout)
	}
}

func TestHuntDefaultSourceByArena(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	setupHuntStore(t, tc)

	var mapCalls, webCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/geocoding/"):
			mapCalls.Add(1)
			_, _ = io.WriteString(w, `{"features":[{"bbox":[73.0,15.0,74.0,16.0]}]}`)
		case r.URL.Path == "/api/interpreter":
			mapCalls.Add(1)
			_, _ = io.WriteString(w, `{"elements":[]}`)
		case r.URL.Path == "/search":
			webCalls.Add(1)
			_, _ = io.WriteString(w, `{"results":[],"key_metadata":{"credits_consumed":1,"credits_remaining":949}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	tc.app.MapTilerBaseURL = server.URL
	tc.app.OverpassURL = server.URL + "/api/interpreter"
	tc.app.ContextDevBaseURL = server.URL

	stdout, _, err := tc.run(t, "hunt", "--arena", "1", "--city", "Goa", "--niche", "tattoo", "--limit", "2", "--json")
	if err != nil {
		t.Fatalf("arena 1 default source error = %v", err)
	}
	var geo huntResult
	if err := json.Unmarshal([]byte(stdout), &geo); err != nil {
		t.Fatal(err)
	}
	if geo.Source != "geo" || mapCalls.Load() == 0 || webCalls.Load() != 0 {
		t.Errorf("arena 1 default = source %q mapCalls %d webCalls %d, want geo", geo.Source, mapCalls.Load(), webCalls.Load())
	}

	mapCalls.Store(0)
	webCalls.Store(0)
	stdout, _, err = tc.run(t, "hunt", "--arena", "3", "--city", "Bangalore", "--niche", "SaaS", "--limit", "2", "--json")
	if err != nil {
		t.Fatalf("arena 3 default source error = %v", err)
	}
	var web huntResult
	if err := json.Unmarshal([]byte(stdout), &web); err != nil {
		t.Fatal(err)
	}
	if web.Source != "web" || webCalls.Load() == 0 || mapCalls.Load() != 0 {
		t.Errorf("arena 3 default = source %q mapCalls %d webCalls %d, want web", web.Source, mapCalls.Load(), webCalls.Load())
	}
}

func TestHuntOverpassEndpointEnvOverride(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	setupHuntStore(t, tc)

	var overpassCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/geocoding/"):
			_, _ = io.WriteString(w, `{"features":[{"bbox":[73.0,15.0,74.0,16.0]}]}`)
		case r.URL.Path == "/custom/interpreter":
			overpassCalls.Add(1)
			_, _ = io.WriteString(w, `{"elements":[]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	tc.app.MapTilerBaseURL = server.URL
	tc.env["ARX_OVERPASS_URL"] = server.URL + "/custom/interpreter"

	stdout, _, err := tc.run(t, "hunt", "--arena", "1", "--city", "Goa", "--niche", "tattoo", "--limit", "2", "--source", "geo", "--json")
	if err != nil {
		t.Fatalf("hunt with ARX_OVERPASS_URL error = %v", err)
	}
	var result huntResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	if overpassCalls.Load() != 1 {
		t.Errorf("custom Overpass endpoint calls = %d, want 1", overpassCalls.Load())
	}
	if result.Count != 0 {
		t.Errorf("Count = %d, want 0", result.Count)
	}
}

func TestHuntHumanOutput(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	setupHuntStore(t, tc)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/geocoding/"):
			_, _ = io.WriteString(w, `{"features":[{"bbox":[73.0,15.0,74.0,16.0]}]}`)
		case r.URL.Path == "/api/interpreter":
			_, _ = io.WriteString(w, `{"elements":[
				{"type":"node","id":1,"lat":15.1,"lon":73.1,"tags":{"name":"Ink Studio","shop":"tattoo","phone":"12345"}},
				{"type":"node","id":2,"lat":15.2,"lon":73.2,"tags":{"name":"No Contact","shop":"tattoo"}}
			]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	tc.app.MapTilerBaseURL = server.URL
	tc.app.OverpassURL = server.URL + "/api/interpreter"

	stdout, stderr, err := tc.run(t, "hunt", "--arena", "1", "--city", "Goa", "--niche", "tattoo", "--limit", "2", "--source", "geo")
	if err != nil {
		t.Fatalf("hunt human error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	for _, want := range []string{
		"arx hunt (geo)",
		"arena: 1",
		"city: Goa",
		"niche: tattoo",
		"leads: 2",
		"Ink Studio",
		"phone: 12345",
		"website_missing: true",
		"No Contact",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}
}

func TestHuntValidationAndMissingKeys(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "missing arena", args: []string{"hunt", "--city", "Goa", "--niche", "tattoo", "--json"}, want: "arena"},
		{name: "arena too high", args: []string{"hunt", "--arena", "5", "--city", "Goa", "--niche", "tattoo", "--json"}, want: "arena"},
		{name: "missing city", args: []string{"hunt", "--arena", "1", "--niche", "tattoo", "--json"}, want: "city"},
		{name: "missing niche", args: []string{"hunt", "--arena", "1", "--city", "Goa", "--json"}, want: "niche"},
		{name: "bad limit", args: []string{"hunt", "--arena", "1", "--city", "Goa", "--niche", "tattoo", "--limit", "0", "--json"}, want: "limit"},
		{name: "bad source", args: []string{"hunt", "--arena", "1", "--city", "Goa", "--niche", "tattoo", "--source", "ftp", "--json"}, want: "source"},
		{name: "web limit too high", args: []string{"hunt", "--arena", "3", "--city", "Goa", "--niche", "saas", "--limit", "101", "--source", "web", "--json"}, want: "limit"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tc := newTestCLI(t)
			setupHuntStore(t, tc)
			stdout, _, err := tc.run(t, tt.args...)
			if err == nil {
				t.Fatalf("run(%v) error = nil, want validation error", tt.args)
			}
			if !strings.Contains(strings.ToLower(err.Error()), tt.want) {
				t.Errorf("error = %v, want mention %q", err, tt.want)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want empty on validation error", stdout)
			}
		})
	}

	t.Run("missing MapTiler key", func(t *testing.T) {
		tc := newTestCLI(t)
		tc.writeDotEnv(t, "GROQ_API_KEY=gsk_test\nCONTEXT_DEV_API_KEY=ctx_test\n")
		if _, _, err := tc.run(t, "init", "--json"); err != nil {
			t.Fatal(err)
		}
		_, _, err := tc.run(t, "hunt", "--arena", "1", "--city", "Goa", "--niche", "tattoo", "--json")
		if err == nil || !strings.Contains(err.Error(), "MAPTILER_API_KEY") {
			t.Fatalf("error = %v, want missing MAPTILER_API_KEY", err)
		}
	})

	t.Run("missing Context.dev key", func(t *testing.T) {
		tc := newTestCLI(t)
		tc.writeDotEnv(t, "GROQ_API_KEY=gsk_test\nMAPTILER_API_KEY=map_test\n")
		if _, _, err := tc.run(t, "init", "--json"); err != nil {
			t.Fatal(err)
		}
		_, _, err := tc.run(t, "hunt", "--arena", "3", "--city", "Bangalore", "--niche", "SaaS", "--json")
		if err == nil || !strings.Contains(err.Error(), "CONTEXT_DEV_API_KEY") {
			t.Fatalf("error = %v, want missing CONTEXT_DEV_API_KEY", err)
		}
	})

	t.Run("database not initialized", func(t *testing.T) {
		tc := newTestCLI(t)
		tc.writeDotEnv(t, allRequiredDotEnv)
		_, _, err := tc.run(t, "hunt", "--arena", "1", "--city", "Goa", "--niche", "tattoo", "--json")
		if err == nil || !strings.Contains(err.Error(), "arx init") {
			t.Fatalf("error = %v, want database not initialized", err)
		}
	})
}

var _ = time.Second
