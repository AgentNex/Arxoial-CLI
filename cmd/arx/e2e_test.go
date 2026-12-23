package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestEndToEndDryRunLoop exercises the full mocked pipeline:
// init -> status -> hunt -> audit -> demo -> pitch --dry-run -> status.
func TestEndToEndDryRunLoop(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	tc.writeDotEnv(t, allRequiredDotEnv)

	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<html><head><meta name="viewport" content="width=device-width"></head><body>Ink Active</body></html>`)
	}))
	defer site.Close()

	geoServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/geocoding/"):
			_, _ = io.WriteString(w, `{"features":[{"bbox":[73.98,15.58,74.02,15.62]}]}`)
		case r.URL.Path == "/api/interpreter":
			_, _ = io.WriteString(w, `{"elements":[{"type":"node","id":1,"lat":15.601,"lon":73.991,"tags":{"name":"Ink Active Studio","shop":"tattoo","phone":"+91 98765 43210","website":"`+site.URL+`"}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer geoServer.Close()
	tc.app.MapTilerBaseURL = geoServer.URL
	tc.app.OverpassURL = geoServer.URL + "/api/interpreter"

	scrapeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"url":      site.URL,
			"markdown": map[string]any{"requested": true, "success": true, "data": "# Ink Active\nTattoo studio in Goa"},
			"key_metadata": map[string]any{
				"credits_consumed":  1,
				"credits_remaining": 949,
			},
		})
	}))
	defer scrapeSrv.Close()
	tc.app.ContextDevBaseURL = scrapeSrv.URL

	groqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model          string `json:"model"`
			ResponseFormat struct {
				JSONSchema struct {
					Name string `json:"name"`
				} `json:"json_schema"`
			} `json:"response_format"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch body.ResponseFormat.JSONSchema.Name {
		case "arx_audit":
			writeCLIGroqAuditResponse(w, body.Model, `{
				"arena": 1,
				"leak_score": 88,
				"pain_point": "High-ticket tattoo traffic lands in raw IG DMs with no price filter",
				"recommended_template": "estimator",
				"recommended_price_inr": 6500,
				"whatsapp_hook": "Here is a 30-second fix for your bookings."
			}`)
		case "arx_pitch":
			writePingResponse(w, body.Model, `{"subject":"A sharper booking flow","message":"Hi Ink Active, quick idea for your booking flow."}`)
		default:
			http.Error(w, "unexpected schema "+body.ResponseFormat.JSONSchema.Name, http.StatusBadRequest)
		}
	}))
	defer groqSrv.Close()
	tc.app.GroqBaseURL = groqSrv.URL

	demoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/demos" {
			t.Errorf("demo path = %q, want /api/demos", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"url":  "https://demo.example.workers.dev/demo/ink-active-e2e",
			"slug": "ink-active-e2e",
		})
	}))
	defer demoSrv.Close()
	tc.app.DemoWorkerURL = demoSrv.URL

	steps := []struct {
		name string
		args []string
	}{
		{name: "init", args: []string{"init", "--json"}},
		{name: "status", args: []string{"status", "--json"}},
		{name: "hunt", args: []string{"hunt", "--arena", "1", "--city", "Goa", "--niche", "tattoo", "--limit", "5", "--source", "geo", "--json"}},
		{name: "audit", args: []string{"audit", "--max-credits", "5", "--min-score", "70", "--json"}},
		{name: "demo", args: []string{"demo", "create", "--lead-id", "1", "--json"}},
		{name: "pitch", args: []string{"pitch", "--lead-id", "1", "--channel", "whatsapp", "--dry-run", "--json"}},
		{name: "status", args: []string{"status", "--json"}},
	}
	for _, step := range steps {
		stdout, stderr, err := tc.run(t, step.args...)
		if err != nil {
			t.Fatalf("%s error = %v\nstdout: %s\nstderr: %s", step.name, err, stdout, stderr)
		}
		if stderr != "" {
			t.Errorf("%s stderr = %q, want empty", step.name, stderr)
		}
	}

	final, stderr, err := tc.run(t, "status", "--json")
	if err != nil {
		t.Fatalf("final status error = %v (stderr %s)", err, stderr)
	}
	var status statusResult
	if err := json.Unmarshal([]byte(final), &status); err != nil {
		t.Fatalf("invalid final status JSON: %v\n%s", err, final)
	}
	if status.Pipeline.Total != 1 {
		t.Errorf("final pipeline total = %d, want 1", status.Pipeline.Total)
	}
	if status.Pipeline.Counts.DemoReady != 1 || status.Pipeline.Counts.Pitched != 0 {
		t.Errorf("final counts = %+v, want DEMO_READY 1 and PITCHED 0 after dry run", status.Pipeline.Counts)
	}
	if status.ContextDev.CreditsUsed != 1 {
		t.Errorf("Context.dev credits used = %d, want 1", status.ContextDev.CreditsUsed)
	}
}
