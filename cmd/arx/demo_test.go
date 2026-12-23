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

	"github.com/arxoial/arxoial/internal/store"
)

func setupDemoCLI(t *testing.T, tc *testCLI) *store.Store {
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

func auditedLeadFixture(name string) store.Lead {
	return store.Lead{
		Arena:               1,
		Niche:               "tattoo",
		Name:                name,
		City:                "Goa",
		Phone:               "9876543210",
		Instagram:           "@inkactive",
		Website:             "https://inkactive.example",
		Status:              store.StatusAudited,
		LeakScore:           88,
		PainPoint:           "Sending high-ticket tattoo traffic to raw IG DMs with no price filter",
		RecommendedTemplate: "estimator",
		RecommendedPriceINR: 6500,
		PrecheckJSON:        `{"needs_teardown":true,"whatsapp_hook":"Here is a 30-second fix."}`,
	}
}

func TestDemoCreateJSONEndToEnd(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	st := setupDemoCLI(t, tc)
	ctx := context.Background()
	lead, err := st.UpsertLead(ctx, auditedLeadFixture("Ink Active"))
	if err != nil {
		t.Fatal(err)
	}

	var gotAuth, gotPath string
	var gotBody struct {
		Slug        string `json:"slug"`
		Template    string `json:"template"`
		Watermarked *bool  `json:"watermarked"`
		UPIID       string `json:"upi_id"`
		Lead        struct {
			ID                  int64  `json:"id"`
			Arena               int    `json:"arena"`
			Niche               string `json:"niche"`
			Name                string `json:"name"`
			City                string `json:"city"`
			Phone               string `json:"phone"`
			Instagram           string `json:"instagram"`
			Website             string `json:"website"`
			PainPoint           string `json:"pain_point"`
			RecommendedTemplate string `json:"recommended_template"`
			RecommendedPriceINR int    `json:"recommended_price_inr"`
			WhatsAppHook        string `json:"whatsapp_hook"`
		} `json:"lead"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("decode demo worker request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"url":  "https://demo.example.workers.dev/demo/ink-active-abc123",
			"slug": "ink-active-abc123",
		})
	}))
	defer srv.Close()
	tc.app.DemoWorkerURL = srv.URL

	stdout, stderr, err := tc.run(t, "demo", "create", "--lead-id", "1", "--json")
	if err != nil {
		t.Fatalf("demo create --json error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	var result demoCreateResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	if result.LeadID != lead.ID || result.LeadName != "Ink Active" || result.Template != "estimator" {
		t.Errorf("result = %+v", result)
	}
	if result.Slug != "ink-active-abc123" || result.DemoURL != "https://demo.example.workers.dev/demo/ink-active-abc123" {
		t.Errorf("result URL/slug = %+v", result)
	}
	if !result.Watermarked || result.Status != string(store.StatusDemoReady) {
		t.Errorf("watermark/status = %+v", result)
	}
	if !strings.Contains(stdout, `"demo_url"`) || !strings.Contains(stdout, `"slug"`) {
		t.Errorf("JSON missing expected keys:\n%s", stdout)
	}

	if gotPath != "/api/demos" {
		t.Errorf("worker path = %q, want /api/demos", gotPath)
	}
	if gotAuth != "Bearer demo_secret" {
		t.Errorf("Authorization = %q, want Bearer demo_secret", gotAuth)
	}
	if gotBody.Template != "estimator" || gotBody.Watermarked == nil || !*gotBody.Watermarked || gotBody.UPIID != "arx@upi" {
		t.Errorf("worker body = %+v", gotBody)
	}
	if gotBody.Lead.ID != lead.ID || gotBody.Lead.Name != "Ink Active" || gotBody.Lead.Phone != "9876543210" ||
		gotBody.Lead.Instagram != "@inkactive" || gotBody.Lead.Website != "https://inkactive.example" ||
		gotBody.Lead.PainPoint == "" || gotBody.Lead.RecommendedPriceINR != 6500 ||
		gotBody.Lead.WhatsAppHook != "Here is a 30-second fix." {
		t.Errorf("worker lead = %+v", gotBody.Lead)
	}

	stored, found, err := st.GetLead(ctx, lead.ID)
	if err != nil || !found {
		t.Fatalf("GetLead = found %t err %v", found, err)
	}
	if stored.DemoURL != result.DemoURL {
		t.Errorf("stored DemoURL = %q, want %q", stored.DemoURL, result.DemoURL)
	}
	if stored.Status != store.StatusDemoReady {
		t.Errorf("stored Status = %q, want DEMO_READY", stored.Status)
	}
	if stored.LeakScore != 88 || stored.RecommendedPriceINR != 6500 {
		t.Errorf("audit fields changed: %+v", stored)
	}
}

func TestDemoCreateTemplateOverrideAndHumanOutput(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	st := setupDemoCLI(t, tc)
	ctx := context.Background()
	lead, err := st.UpsertLead(ctx, auditedLeadFixture("Ink Active"))
	if err != nil {
		t.Fatal(err)
	}

	var gotTemplate string
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body struct {
			Template string `json:"template"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotTemplate = body.Template
		_ = json.NewEncoder(w).Encode(map[string]string{
			"url":  "https://demo.example.workers.dev/demo/ink-flagship",
			"slug": "ink-flagship",
		})
	}))
	defer srv.Close()
	tc.app.DemoWorkerURL = srv.URL

	stdout, stderr, err := tc.run(t, "demo", "create", "--lead-id", "1", "--template", "flagship")
	if err != nil {
		t.Fatalf("demo create error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	if gotTemplate != "flagship" {
		t.Errorf("worker template = %q, want flagship", gotTemplate)
	}
	for _, want := range []string{
		"arx demo create",
		"lead: Ink Active (id=" + jsonNumber(lead.ID) + ")",
		"template: flagship",
		"slug: ink-flagship",
		"demo_url: https://demo.example.workers.dev/demo/ink-flagship",
		"watermarked: true",
		"status: DEMO_READY",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}
	if calls.Load() != 1 {
		t.Errorf("worker calls = %d, want 1", calls.Load())
	}
}

func jsonNumber(id int64) string {
	raw, _ := json.Marshal(id)
	return string(raw)
}

func TestDemoCreateDefaultsTemplateWhenLeadTemplateBlank(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	st := setupDemoCLI(t, tc)
	ctx := context.Background()
	lead := auditedLeadFixture("Blank Template")
	lead.RecommendedTemplate = ""
	if _, err := st.UpsertLead(ctx, lead); err != nil {
		t.Fatal(err)
	}

	var gotTemplate string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Template string `json:"template"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotTemplate = body.Template
		_ = json.NewEncoder(w).Encode(map[string]string{
			"url":  "https://demo.example.workers.dev/demo/blank",
			"slug": "blank",
		})
	}))
	defer srv.Close()
	tc.app.DemoWorkerURL = srv.URL

	if _, _, err := tc.run(t, "demo", "create", "--lead-id", "1", "--json"); err != nil {
		t.Fatalf("demo create error = %v", err)
	}
	if gotTemplate != "estimator" {
		t.Errorf("template = %q, want default estimator", gotTemplate)
	}
}

func TestDemoCreateValidationAndErrors(t *testing.T) {
	t.Parallel()

	t.Run("flag validation", func(t *testing.T) {
		tc := newTestCLI(t)
		setupDemoCLI(t, tc)
		for _, args := range [][]string{
			{"demo", "create"},
			{"demo", "create", "--lead-id", "0"},
			{"demo", "create", "--lead-id", "-1"},
			{"demo", "create", "--lead-id", "1", "--template", "neon"},
		} {
			stdout, _, err := tc.run(t, append(args, "--json")...)
			if err == nil {
				t.Errorf("%v error = nil, want validation error", args)
			}
			if stdout != "" {
				t.Errorf("%v stdout = %q, want empty on error", args, stdout)
			}
		}
	})

	t.Run("lead status and missing lead", func(t *testing.T) {
		tc := newTestCLI(t)
		st := setupDemoCLI(t, tc)
		ctx := context.Background()
		if _, err := st.UpsertLead(ctx, store.Lead{
			Arena: 1, Niche: "tattoo", Name: "Not Audited", City: "Goa", Status: store.StatusPrechecked,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.UpsertLead(ctx, store.Lead{
			Arena: 1, Niche: "tattoo", Name: "Still Hunted", City: "Goa", Status: store.StatusHunted,
		}); err != nil {
			t.Fatal(err)
		}

		for _, id := range []string{"1", "2", "999"} {
			stdout, _, err := tc.run(t, "demo", "create", "--lead-id", id, "--json")
			if err == nil {
				t.Errorf("lead %s error = nil, want error", id)
			}
			if stdout != "" {
				t.Errorf("lead %s stdout = %q, want empty", id, stdout)
			}
		}
	})

	t.Run("missing config", func(t *testing.T) {
		cases := []struct {
			name    string
			env     string
			wantErr string
		}{
			{
				name:    "missing worker url",
				env:     "GROQ_API_KEY=gsk_test\nCONTEXT_DEV_API_KEY=ctx_test\nMAPTILER_API_KEY=map_test\nARX_DEMO_API_SECRET=demo_secret\n",
				wantErr: "ARX_DEMO_WORKER_URL",
			},
			{
				name:    "missing api secret",
				env:     "GROQ_API_KEY=gsk_test\nCONTEXT_DEV_API_KEY=ctx_test\nMAPTILER_API_KEY=map_test\nARX_DEMO_WORKER_URL=https://demo.example.workers.dev\n",
				wantErr: "ARX_DEMO_API_SECRET",
			},
		}
		for _, tcCase := range cases {
			t.Run(tcCase.name, func(t *testing.T) {
				tc := newTestCLI(t)
				tc.writeDotEnv(t, tcCase.env)
				if _, _, err := tc.run(t, "init", "--json"); err != nil {
					t.Fatal(err)
				}
				stdout, _, err := tc.run(t, "demo", "create", "--lead-id", "1", "--json")
				if err == nil || !strings.Contains(err.Error(), tcCase.wantErr) {
					t.Fatalf("error = %v, want %s", err, tcCase.wantErr)
				}
				if stdout != "" {
					t.Errorf("stdout = %q, want empty", stdout)
				}
			})
		}
	})

	t.Run("uninitialized database", func(t *testing.T) {
		tc := newTestCLI(t)
		tc.writeDotEnv(t, allRequiredDotEnv)
		stdout, _, err := tc.run(t, "demo", "create", "--lead-id", "1", "--json")
		if err == nil || !strings.Contains(err.Error(), "arx init") {
			t.Fatalf("error = %v, want arx init hint", err)
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want empty", stdout)
		}
	})

	t.Run("worker failure leaves lead audited", func(t *testing.T) {
		tc := newTestCLI(t)
		st := setupDemoCLI(t, tc)
		ctx := context.Background()
		lead, err := st.UpsertLead(ctx, auditedLeadFixture("Ink Active"))
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"error":"kv_unavailable"}`, http.StatusInternalServerError)
		}))
		defer srv.Close()
		tc.app.DemoWorkerURL = srv.URL

		stdout, _, err := tc.run(t, "demo", "create", "--lead-id", "1", "--json")
		if err == nil {
			t.Fatal("demo create error = nil, want worker error")
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want empty on error", stdout)
		}
		stored, found, err := st.GetLead(ctx, lead.ID)
		if err != nil || !found {
			t.Fatalf("GetLead = found %t err %v", found, err)
		}
		if stored.Status != store.StatusAudited || stored.DemoURL != "" {
			t.Errorf("lead changed after worker failure: %+v", stored)
		}
	})
}
