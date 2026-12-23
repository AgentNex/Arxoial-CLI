package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/arxoial/arxoial/internal/store"
)

var auditNow = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

func setupAuditCLI(t *testing.T, tc *testCLI) *store.Store {
	t.Helper()
	tc.writeDotEnv(t, allRequiredDotEnv)
	if _, _, err := tc.run(t, "init", "--json"); err != nil {
		t.Fatalf("init error = %v", err)
	}
	st, err := store.Open(context.Background(), filepath.Join(tc.homeDir, ".arxoial", "arxoial.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func writeCLIGroqAuditResponse(w http.ResponseWriter, model, content string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("x-ratelimit-remaining-tokens", "7777")
	w.Header().Set("x-ratelimit-remaining-requests", "123")
	w.Header().Set("x-ratelimit-reset-tokens", "5s")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"model": model,
		"choices": []map[string]any{{
			"message": map[string]any{"role": "assistant", "content": content},
		}},
	})
}

func TestAuditJSONEndToEnd(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	st := setupAuditCLI(t, tc)
	ctx := context.Background()

	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<html><head><meta name="viewport" content="width=device-width"></head><body>hi</body></html>`)
	}))
	defer site.Close()

	for _, lead := range []store.Lead{
		{Arena: 1, Niche: "tattoo", Name: "No Site", City: "Goa", Status: store.StatusHunted},
		{Arena: 1, Niche: "tattoo", Name: "Bio Link", City: "Goa", Website: "https://linktr.ee/bio", Status: store.StatusHunted},
		{Arena: 1, Niche: "tattoo", Name: "Ink Active", City: "Goa", Phone: "9876543210", Website: site.URL, Status: store.StatusHunted},
	} {
		if _, err := st.UpsertLead(ctx, lead); err != nil {
			t.Fatalf("upsert %q: %v", lead.Name, err)
		}
	}

	var scrapeCalls atomic.Int32
	scrapeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scrapeCalls.Add(1)
		if r.URL.Path != "/web/scrape" {
			t.Errorf("path = %q, want /web/scrape", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer ctx_test" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"url":      site.URL,
			"markdown": map[string]any{"requested": true, "success": true, "data": "# Ink Active\nTattoo studio in Goa"},
			"key_metadata": map[string]any{
				"credits_consumed":  1,
				"credits_remaining": 946,
			},
		})
	}))
	defer scrapeSrv.Close()
	groqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		writeCLIGroqAuditResponse(w, body.Model, `{
			"arena": 1,
			"leak_score": 88,
			"pain_point": "Sending high-ticket tattoo traffic to raw IG DMs with no price filter",
			"recommended_template": "estimator",
			"recommended_price_inr": 6500,
			"whatsapp_hook": "Here is a 30-second fix for your bookings."
		}`)
	}))
	defer groqSrv.Close()

	tc.app.ContextDevBaseURL = scrapeSrv.URL
	tc.app.GroqBaseURL = groqSrv.URL

	stdout, stderr, err := tc.run(t, "audit", "--max-credits", "5", "--min-score", "70", "--json")
	if err != nil {
		t.Fatalf("audit --json error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	var result auditResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("audit --json invalid JSON: %v\n%s", err, stdout)
	}
	if result.Prechecked != 3 || result.HighOpportunity != 2 || result.Eligible != 1 {
		t.Errorf("precheck fields = %+v", result)
	}
	if result.Audited != 1 || result.SkippedBudget != 0 || result.Qualified != 1 {
		t.Errorf("audit fields = %+v", result)
	}
	if result.CreditsUsed != 1 || result.CreditsRemaining != 949 || result.CreditCap != 950 {
		t.Errorf("credits = %+v", result)
	}
	if result.MaxCredits != 5 || result.MinScore != 70 {
		t.Errorf("max/min = %d/%d, want 5/70", result.MaxCredits, result.MinScore)
	}
	if len(result.Leads) != 1 {
		t.Fatalf("Leads = %+v, want 1", result.Leads)
	}
	lead := result.Leads[0]
	if lead.Name != "Ink Active" || lead.LeakScore != 88 || lead.RecommendedTemplate != "estimator" ||
		lead.RecommendedPriceINR != 6500 || lead.WhatsAppHook == "" || !lead.Qualified {
		t.Errorf("lead result = %+v", lead)
	}
	if !strings.Contains(stdout, `"leads": [`) {
		t.Errorf("JSON should contain leads array:\n%s", stdout)
	}
	if scrapeCalls.Load() != 1 {
		t.Errorf("scrape calls = %d, want 1", scrapeCalls.Load())
	}
	used, err := st.CreditsUsed(ctx, store.ProviderContextDev, store.MonthKey(fixedNow))
	if err != nil {
		t.Fatal(err)
	}
	if used != 1 {
		t.Errorf("credit ledger = %d, want 1", used)
	}
	audited, err := st.ListLeadsByStatus(ctx, store.StatusAudited)
	if err != nil {
		t.Fatal(err)
	}
	if len(audited) != 1 || audited[0].Name != "Ink Active" {
		t.Errorf("AUDITED leads = %+v", audited)
	}
}

func TestAuditHumanOutputAndMaxCredits(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	st := setupAuditCLI(t, tc)
	ctx := context.Background()

	site1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<meta name="viewport" content="width=device-width">`)
	}))
	defer site1.Close()
	site2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<meta name="viewport" content="width=device-width">`)
	}))
	defer site2.Close()
	for _, lead := range []store.Lead{
		{Arena: 1, Niche: "tattoo", Name: "Site One", City: "Goa", Website: site1.URL, Status: store.StatusHunted},
		{Arena: 1, Niche: "tattoo", Name: "Site Two", City: "Goa", Website: site2.URL, Status: store.StatusHunted},
	} {
		if _, err := st.UpsertLead(ctx, lead); err != nil {
			t.Fatal(err)
		}
	}

	var scrapeCalls atomic.Int32
	scrapeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scrapeCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"markdown":     map[string]any{"requested": true, "success": true, "data": "# Site"},
			"key_metadata": map[string]any{"credits_consumed": 1, "credits_remaining": 948},
		})
	}))
	defer scrapeSrv.Close()
	groqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		writeCLIGroqAuditResponse(w, body.Model, `{"arena":1,"leak_score":88,"pain_point":"weak site","recommended_template":"estimator","recommended_price_inr":6500,"whatsapp_hook":"hook"}`)
	}))
	defer groqSrv.Close()
	tc.app.ContextDevBaseURL = scrapeSrv.URL
	tc.app.GroqBaseURL = groqSrv.URL

	stdout, stderr, err := tc.run(t, "audit", "--max-credits", "1")
	if err != nil {
		t.Fatalf("audit error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	for _, want := range []string{
		"arx audit",
		"prechecked: 2",
		"eligible: 2",
		"audited: 1",
		"skipped_budget: 1",
		"credits: 1 used, 949 remaining (cap 950)",
		"score=88",
		"qualified=true",
		"pain_point: weak site",
		"template: estimator",
		"price_inr: 6500",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}
	if scrapeCalls.Load() != 1 {
		t.Errorf("scrape calls = %d, want 1", scrapeCalls.Load())
	}
}

func TestAuditLeadIDFlagAndValidation(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	st := setupAuditCLI(t, tc)
	ctx := context.Background()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<meta name="viewport" content="width=device-width">`)
	}))
	defer site.Close()
	target, err := st.UpsertLead(ctx, store.Lead{Arena: 1, Niche: "tattoo", Name: "Target", City: "Goa", Website: site.URL, Status: store.StatusHunted})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertLead(ctx, store.Lead{Arena: 1, Niche: "tattoo", Name: "Other", City: "Goa", Website: site.URL, Status: store.StatusHunted}); err != nil {
		t.Fatal(err)
	}

	vars := map[string]string{
		"CONTEXT_DEV_API_KEY": "ctx_test",
		"MAPTILER_API_KEY":    "map_test",
	}
	for k, v := range vars {
		if v == "" {
			delete(vars, k)
		}
	}

	scrapeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"markdown":     map[string]any{"requested": true, "success": true, "data": "# Target"},
			"key_metadata": map[string]any{"credits_consumed": 1},
		})
	}))
	defer scrapeSrv.Close()
	groqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		writeCLIGroqAuditResponse(w, body.Model, `{"arena":1,"leak_score":80,"pain_point":"p","recommended_template":"flagship","recommended_price_inr":7500,"whatsapp_hook":"h"}`)
	}))
	defer groqSrv.Close()
	tc.app.ContextDevBaseURL = scrapeSrv.URL
	tc.app.GroqBaseURL = groqSrv.URL

	stdout, stderr, err := tc.run(t, "audit", "--lead-id", "1", "--json")
	if err != nil {
		t.Fatalf("audit --lead-id error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q", stderr)
	}
	var result auditResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	if result.Audited != 1 || len(result.Leads) != 1 || result.Leads[0].ID != target.ID {
		t.Errorf("result = %+v, want only lead %d", result, target.ID)
	}

	for _, args := range [][]string{
		{"audit", "--lead-id", "-1"},
		{"audit", "--max-credits", "-1"},
		{"audit", "--min-score", "101"},
		{"audit", "--min-score", "-1"},
	} {
		stdout, _, err := tc.run(t, append(args, "--json")...)
		if err == nil {
			t.Errorf("%v error = nil, want validation error", args)
		}
		if stdout != "" {
			t.Errorf("%v stdout = %q, want empty on error", args, stdout)
		}
	}
}

func TestAuditMissingKeysAndUninitializedDB(t *testing.T) {
	t.Parallel()

	t.Run("missing context key", func(t *testing.T) {
		tc := newTestCLI(t)
		tc.writeDotEnv(t, "GROQ_API_KEY=gsk_test\nMAPTILER_API_KEY=map_test\n")
		if _, _, err := tc.run(t, "init", "--json"); err != nil {
			t.Fatal(err)
		}
		stdout, _, err := tc.run(t, "audit", "--json")
		if err == nil || !strings.Contains(err.Error(), "CONTEXT_DEV_API_KEY") {
			t.Fatalf("error = %v, want CONTEXT_DEV_API_KEY", err)
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want empty", stdout)
		}
	})

	t.Run("missing groq key", func(t *testing.T) {
		tc := newTestCLI(t)
		tc.writeDotEnv(t, "CONTEXT_DEV_API_KEY=ctx_test\nMAPTILER_API_KEY=map_test\n")
		if _, _, err := tc.run(t, "init", "--json"); err != nil {
			t.Fatal(err)
		}
		stdout, _, err := tc.run(t, "audit", "--json")
		if err == nil || !strings.Contains(err.Error(), "GROQ_API_KEY") {
			t.Fatalf("error = %v, want GROQ_API_KEY", err)
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want empty", stdout)
		}
	})

	t.Run("uninitialized database", func(t *testing.T) {
		tc := newTestCLI(t)
		tc.writeDotEnv(t, allRequiredDotEnv)
		stdout, _, err := tc.run(t, "audit", "--json")
		if err == nil || !strings.Contains(err.Error(), "arx init") {
			t.Fatalf("error = %v, want arx init hint", err)
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want empty", stdout)
		}
	})
}
