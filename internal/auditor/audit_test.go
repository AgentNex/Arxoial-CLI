package auditor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/arxoial/arxoial/internal/ai"
	"github.com/arxoial/arxoial/internal/store"
)

func writeGroqAuditResponse(w http.ResponseWriter, model, content string) {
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

func newAuditRouter(t *testing.T, baseURL string, st *store.Store) *ai.Router {
	t.Helper()
	router, err := ai.NewRouter(ai.Options{
		APIKey:  "gsk_test",
		BaseURL: baseURL,
		Store:   st,
		Now:     func() time.Time { return time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC) },
		Sleep:   func(context.Context, time.Duration) error { return nil },
	})
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	return router
}

func TestAuditEndToEndRespectsMaxCredits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := testStore(t)

	activeSite := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<html><head><meta name="viewport" content="width=device-width"></head><body><h1>Studio</h1></body></html>`)
	}))
	defer activeSite.Close()
	secondActiveSite := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<html><head><meta name="viewport" content="width=device-width"></head><body>second</body></html>`)
	}))
	defer secondActiveSite.Close()

	for _, lead := range []store.Lead{
		{Arena: 1, Niche: "tattoo", Name: "No Site", City: "Goa", Status: store.StatusHunted},
		{Arena: 1, Niche: "tattoo", Name: "Link Bio", City: "Goa", Website: "https://linktr.ee/linkbio", Status: store.StatusHunted},
		{Arena: 1, Niche: "tattoo", Name: "Active One", City: "Goa", Website: activeSite.URL, Status: store.StatusHunted},
		{Arena: 1, Niche: "tattoo", Name: "Active Two", City: "Goa", Website: secondActiveSite.URL, Status: store.StatusHunted},
	} {
		if _, err := st.UpsertLead(ctx, lead); err != nil {
			t.Fatalf("upsert %s: %v", lead.Name, err)
		}
	}

	var scrapeCalls atomic.Int32
	scrapeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scrapeCalls.Add(1)
		if r.URL.Path != "/web/scrape" {
			t.Errorf("scrape path = %q, want /web/scrape", r.URL.Path)
		}
		if r.Method != http.MethodPost {
			t.Errorf("scrape method = %q, want POST", r.Method)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer ctx_test" {
			t.Errorf("Authorization = %q, want Bearer ctx_test", got)
		}
		var body struct {
			URL     string `json:"url"`
			Formats struct {
				Markdown bool `json:"markdown"`
			} `json:"formats"`
			SharedParams struct {
				MainContentOnly bool `json:"mainContentOnly"`
			} `json:"sharedParams"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode scrape request: %v", err)
		}
		if body.URL != activeSite.URL {
			t.Errorf("scrape url = %q, want %q", body.URL, activeSite.URL)
		}
		if !body.Formats.Markdown || !body.SharedParams.MainContentOnly {
			t.Errorf("scrape formats/shared = %+v/%+v, want markdown + mainContentOnly", body.Formats, body.SharedParams)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"url": body.URL,
			"markdown": map[string]any{
				"requested": true,
				"success":   true,
				"data":      "# Active One\n\nWe are a tattoo studio in Goa. Book via Instagram DM.",
			},
			"request_id": "req_test",
			"key_metadata": map[string]any{
				"credits_consumed":  1,
				"credits_remaining": 949,
			},
		})
	}))
	defer scrapeSrv.Close()

	var groqCalls atomic.Int32
	groqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		groqCalls.Add(1)
		if r.URL.Path != "/chat/completions" {
			t.Errorf("groq path = %q, want /chat/completions", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer gsk_test" {
			t.Errorf("groq Authorization = %q", got)
		}
		var body struct {
			Model          string `json:"model"`
			ResponseFormat struct {
				Type       string `json:"type"`
				JSONSchema struct {
					Name   string         `json:"name"`
					Strict bool           `json:"strict"`
					Schema map[string]any `json:"schema"`
				} `json:"json_schema"`
			} `json:"response_format"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode groq request: %v", err)
		}
		if body.ResponseFormat.Type != "json_schema" || !body.ResponseFormat.JSONSchema.Strict {
			t.Errorf("response_format = %+v, want strict json_schema", body.ResponseFormat)
		}
		for _, field := range []string{"arena", "leak_score", "pain_point", "recommended_template", "recommended_price_inr", "whatsapp_hook"} {
			req, _ := body.ResponseFormat.JSONSchema.Schema["required"].([]any)
			if !containsAny(req, field) {
				t.Errorf("schema required missing %q: %v", field, body.ResponseFormat.JSONSchema.Schema["required"])
			}
		}
		joined := ""
		for _, msg := range body.Messages {
			joined += msg.Content + "\n"
		}
		if !strings.Contains(joined, "Active One") || !strings.Contains(joined, "We are a tattoo studio in Goa") {
			t.Errorf("groq prompt missing lead metadata or markdown:\n%s", joined)
		}
		writeGroqAuditResponse(w, body.Model, `{
			"arena": 1,
			"leak_score": 88,
			"pain_point": "Sending high-ticket tattoo traffic to raw IG DMs with no price filter",
			"recommended_template": "estimator",
			"recommended_price_inr": 6500,
			"whatsapp_hook": "Namaste! Saw your studio site; here is a 30-second fix for bookings."
		}`)
	}))
	defer groqSrv.Close()

	a, err := NewAuditor(AuditOptions{
		ContextDevAPIKey:  "ctx_test",
		ContextDevBaseURL: scrapeSrv.URL,
		Store:             st,
		Router:            newAuditRouter(t, groqSrv.URL, st),
		Now:               func() time.Time { return time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewAuditor: %v", err)
	}

	summary, err := a.Run(ctx, AuditRequest{MaxCredits: 1, MinScore: 70})
	if err != nil {
		t.Fatalf("Run error = %v", err)
	}
	if summary.Prechecked != 4 {
		t.Errorf("Prechecked = %d, want 4", summary.Prechecked)
	}
	if summary.HighOpportunity != 2 {
		t.Errorf("HighOpportunity = %d, want 2", summary.HighOpportunity)
	}
	if summary.Eligible != 2 {
		t.Errorf("Eligible = %d, want 2", summary.Eligible)
	}
	if summary.Audited != 1 {
		t.Errorf("Audited = %d, want 1", summary.Audited)
	}
	if summary.SkippedBudget != 1 {
		t.Errorf("SkippedBudget = %d, want 1", summary.SkippedBudget)
	}
	if summary.CreditsUsed != 1 {
		t.Errorf("CreditsUsed = %d, want 1", summary.CreditsUsed)
	}
	if summary.CreditsRemaining != 949 || summary.CreditCap != 950 {
		t.Errorf("remaining/cap = %d/%d, want 949/950", summary.CreditsRemaining, summary.CreditCap)
	}
	if summary.Qualified != 1 {
		t.Errorf("Qualified = %d, want 1", summary.Qualified)
	}
	if scrapeCalls.Load() != 1 || groqCalls.Load() != 1 {
		t.Errorf("scrape/groq calls = %d/%d, want 1/1", scrapeCalls.Load(), groqCalls.Load())
	}
	if len(summary.Leads) != 1 {
		t.Fatalf("summary.Leads len = %d, want 1", len(summary.Leads))
	}
	got := summary.Leads[0]
	if got.Name != "Active One" || got.LeakScore != 88 || got.RecommendedTemplate != "estimator" ||
		got.RecommendedPriceINR != 6500 || !got.Qualified || got.WhatsAppHook == "" {
		t.Errorf("audited lead = %+v", got)
	}

	used, err := st.CreditsUsed(ctx, store.ProviderContextDev, store.MonthKey(time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatal(err)
	}
	if used != 1 {
		t.Errorf("credit ledger = %d, want 1", used)
	}

	leads, err := st.ListLeadsByStatus(ctx, store.StatusAudited)
	if err != nil {
		t.Fatal(err)
	}
	if len(leads) != 1 {
		t.Fatalf("AUDITED leads = %d, want 1", len(leads))
	}
	stored := leads[0]
	if stored.LeakScore != 88 || stored.PainPoint == "" || stored.RecommendedTemplate != "estimator" || stored.RecommendedPriceINR != 6500 {
		t.Errorf("stored lead = %+v", stored)
	}
	var pre map[string]any
	if err := json.Unmarshal([]byte(stored.PrecheckJSON), &pre); err != nil {
		t.Fatalf("stored precheck_json invalid: %v", err)
	}
	if pre["whatsapp_hook"] == nil || pre["needs_teardown"] != true {
		t.Errorf("stored precheck_json = %s, want hook + precheck findings", stored.PrecheckJSON)
	}

	prechecked, err := st.CountLeadsByStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if prechecked[store.StatusPrechecked] != 3 {
		t.Errorf("PRECHECKED = %d, want 3", prechecked[store.StatusPrechecked])
	}
}

func containsAny(values []any, want string) bool {
	for _, value := range values {
		if s, ok := value.(string); ok && s == want {
			return true
		}
	}
	return false
}

func TestAuditTruncatesMarkdownForGroq(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := testStore(t)

	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<html><head><meta name="viewport" content="width=device-width"></head><body>ok</body></html>`)
	}))
	defer site.Close()
	if _, err := st.UpsertLead(ctx, store.Lead{Arena: 2, Niche: "cafe", Name: "Long Page", City: "Goa", Website: site.URL, Status: store.StatusHunted}); err != nil {
		t.Fatal(err)
	}

	longMarkdown := "HEAD_MARKER " + strings.Repeat("a", 7000) + " TAIL_MARKER_XYZ"
	scrapeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"markdown":     map[string]any{"requested": true, "success": true, "data": longMarkdown},
			"key_metadata": map[string]any{"credits_consumed": 1},
		})
	}))
	defer scrapeSrv.Close()

	var prompt string
	groqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model    string `json:"model"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, msg := range body.Messages {
			prompt += msg.Content + "\n"
		}
		writeGroqAuditResponse(w, body.Model, `{"arena":2,"leak_score":75,"pain_point":"p","recommended_template":"direct-order","recommended_price_inr":5500,"whatsapp_hook":"h"}`)
	}))
	defer groqSrv.Close()

	a, err := NewAuditor(AuditOptions{
		ContextDevAPIKey:  "ctx_test",
		ContextDevBaseURL: scrapeSrv.URL,
		Store:             st,
		Router:            newAuditRouter(t, groqSrv.URL, st),
		Now:               func() time.Time { return time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	summary, err := a.Run(ctx, AuditRequest{MaxCredits: 1, MinScore: 70})
	if err != nil {
		t.Fatalf("Run error = %v", err)
	}
	if summary.Audited != 1 {
		t.Fatalf("Audited = %d, want 1", summary.Audited)
	}
	if !strings.Contains(prompt, "HEAD_MARKER") {
		t.Error("prompt missing beginning of markdown")
	}
	if strings.Contains(prompt, "TAIL_MARKER_XYZ") {
		t.Error("prompt contains markdown tail; markdown was not truncated to 6000 chars")
	}
	if len([]rune(longMarkdown)) <= 6000 {
		t.Fatal("test markdown not long enough")
	}
	// The truncated markdown block must fit in 6000 characters.
	if strings.Count(prompt, "a") > 6500 {
		t.Errorf("prompt contains too many repeated markdown runes: %d", strings.Count(prompt, "a"))
	}
}

func TestAuditMonthlyCapBlocksBeforeScrape(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := testStore(t)

	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<method name="viewport">`)
	}))
	defer site.Close()
	if _, err := st.UpsertLead(ctx, store.Lead{Arena: 1, Niche: "tattoo", Name: "Capped", City: "Goa", Website: site.URL, Status: store.StatusHunted}); err != nil {
		t.Fatal(err)
	}
	monthKey := store.MonthKey(time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC))
	if err := st.AddCreditUsage(ctx, store.ProviderContextDev, "POST /v1/search", 950, monthKey); err != nil {
		t.Fatal(err)
	}

	var scrapeCalls atomic.Int32
	scrapeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scrapeCalls.Add(1)
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}))
	defer scrapeSrv.Close()
	var groqCalls atomic.Int32
	groqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		groqCalls.Add(1)
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}))
	defer groqSrv.Close()

	a, err := NewAuditor(AuditOptions{
		ContextDevAPIKey:  "ctx_test",
		ContextDevBaseURL: scrapeSrv.URL,
		Store:             st,
		Router:            newAuditRouter(t, groqSrv.URL, st),
		Now:               func() time.Time { return time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	summary, err := a.Run(ctx, AuditRequest{MaxCredits: 20, MinScore: 70})
	if err != nil {
		t.Fatalf("Run error = %v", err)
	}
	if scrapeCalls.Load() != 0 || groqCalls.Load() != 0 {
		t.Errorf("scrape/groq calls = %d/%d, want 0/0", scrapeCalls.Load(), groqCalls.Load())
	}
	if summary.Audited != 0 || summary.SkippedBudget != 1 || summary.CreditsUsed != 0 {
		t.Errorf("summary = %+v, want 0 audited, 1 skipped, 0 used", summary)
	}
	if summary.CreditsRemaining != 0 {
		t.Errorf("CreditsRemaining = %d, want 0", summary.CreditsRemaining)
	}
}

func TestAuditSkipsNonTeardownLeadsWithZeroCredits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := testStore(t)

	if _, err := st.UpsertLead(ctx, store.Lead{Arena: 1, Niche: "tattoo", Name: "No Site", City: "Goa", Status: store.StatusHunted}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertLead(ctx, store.Lead{Arena: 1, Niche: "tattoo", Name: "Bio", City: "Goa", Website: "https://taplink.cc/x", Status: store.StatusHunted}); err != nil {
		t.Fatal(err)
	}

	never := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected external call to %s", r.URL)
		http.Error(w, "unexpected", http.StatusInternalServerError)
	}))
	defer never.Close()

	a, err := NewAuditor(AuditOptions{
		ContextDevAPIKey:  "ctx_test",
		ContextDevBaseURL: never.URL,
		Store:             st,
		Router:            newAuditRouter(t, never.URL, st),
		Now:               func() time.Time { return time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	summary, err := a.Run(ctx, AuditRequest{MaxCredits: 20, MinScore: 70})
	if err != nil {
		t.Fatalf("Run error = %v", err)
	}
	if summary.Prechecked != 2 || summary.HighOpportunity != 2 || summary.Eligible != 0 || summary.Audited != 0 || summary.CreditsUsed != 0 {
		t.Errorf("summary = %+v", summary)
	}
	if len(summary.Leads) != 0 {
		t.Errorf("Leads = %v, want empty", summary.Leads)
	}
}

func TestAuditScrapeHTTPErrorDoesNotChargeLedger(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := testStore(t)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<meta name="viewport" content="width=device-width">`)
	}))
	defer site.Close()
	if _, err := st.UpsertLead(ctx, store.Lead{Arena: 1, Niche: "tattoo", Name: "Err", City: "Goa", Website: site.URL, Status: store.StatusHunted}); err != nil {
		t.Fatal(err)
	}

	scrapeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error_code":"INTERNAL"}`, http.StatusInternalServerError)
	}))
	defer scrapeSrv.Close()

	a, err := NewAuditor(AuditOptions{
		ContextDevAPIKey:  "ctx_test",
		ContextDevBaseURL: scrapeSrv.URL,
		Store:             st,
		Router:            newAuditRouter(t, "http://127.0.0.1:1", st),
		Now:               func() time.Time { return time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Run(ctx, AuditRequest{MaxCredits: 5, MinScore: 70}); err == nil {
		t.Fatal("Run error = nil, want scrape HTTP error")
	}
	used, err := st.CreditsUsed(ctx, store.ProviderContextDev, store.MonthKey(time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatal(err)
	}
	if used != 0 {
		t.Errorf("credits used after failed scrape = %d, want 0", used)
	}
}

func TestAuditGroqFailureStillLogsScrapeCredits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := testStore(t)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<meta name="viewport" content="width=device-width">`)
	}))
	defer site.Close()
	if _, err := st.UpsertLead(ctx, store.Lead{Arena: 1, Niche: "tattoo", Name: "Groq Fail", City: "Goa", Website: site.URL, Status: store.StatusHunted}); err != nil {
		t.Fatal(err)
	}
	scrapeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"markdown":     map[string]any{"requested": true, "success": true, "data": "# Site"},
			"key_metadata": map[string]any{"credits_consumed": 1},
		})
	}))
	defer scrapeSrv.Close()
	groqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		writeGroqAuditResponse(w, body.Model, "not json")
	}))
	defer groqSrv.Close()

	a, err := NewAuditor(AuditOptions{
		ContextDevAPIKey:  "ctx_test",
		ContextDevBaseURL: scrapeSrv.URL,
		Store:             st,
		Router:            newAuditRouter(t, groqSrv.URL, st),
		Now:               func() time.Time { return time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Run(ctx, AuditRequest{MaxCredits: 5, MinScore: 70}); err == nil {
		t.Fatal("Run error = nil, want invalid groq JSON error")
	}
	used, err := st.CreditsUsed(ctx, store.ProviderContextDev, store.MonthKey(time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatal(err)
	}
	if used != 1 {
		t.Errorf("credits used after groq failure = %d, want 1 (scrape still happened)", used)
	}
}

func TestAuditInvalidGroqScoreAndMinScoreQualification(t *testing.T) {
	t.Parallel()

	run := func(t *testing.T, groqContent string, minScore int) (AuditSummary, error) {
		t.Helper()
		ctx := context.Background()
		st := testStore(t)
		site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `<meta name="viewport" content="width=device-width">`)
		}))
		defer site.Close()
		if _, err := st.UpsertLead(ctx, store.Lead{Arena: 1, Niche: "tattoo", Name: "Lead", City: "Goa", Website: site.URL, Status: store.StatusHunted}); err != nil {
			t.Fatal(err)
		}
		scrapeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"markdown":     map[string]any{"requested": true, "success": true, "data": "# Lead"},
				"key_metadata": map[string]any{"credits_consumed": 1},
			})
		}))
		defer scrapeSrv.Close()
		groqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			writeGroqAuditResponse(w, body.Model, groqContent)
		}))
		defer groqSrv.Close()
		a, err := NewAuditor(AuditOptions{
			ContextDevAPIKey:  "ctx_test",
			ContextDevBaseURL: scrapeSrv.URL,
			Store:             st,
			Router:            newAuditRouter(t, groqSrv.URL, st),
			Now:               func() time.Time { return time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC) },
		})
		if err != nil {
			t.Fatal(err)
		}
		return a.Run(ctx, AuditRequest{MaxCredits: 5, MinScore: minScore})
	}

	t.Run("below min score is still audited but not qualified", func(t *testing.T) {
		summary, err := run(t, `{"arena":1,"leak_score":55,"pain_point":"p","recommended_template":"flagship","recommended_price_inr":7500,"whatsapp_hook":"h"}`, 70)
		if err != nil {
			t.Fatalf("Run error = %v", err)
		}
		if summary.Audited != 1 || summary.Qualified != 0 || len(summary.Leads) != 1 || summary.Leads[0].Qualified {
			t.Errorf("summary = %+v, want audited=1 qualified=0", summary)
		}
	})

	t.Run("invalid json errors", func(t *testing.T) {
		if _, err := run(t, "not json", 70); err == nil {
			t.Fatal("Run error = nil, want invalid JSON error")
		}
	})

	t.Run("price outside business band errors", func(t *testing.T) {
		_, err := run(t, `{"arena":1,"leak_score":88,"pain_point":"p","recommended_template":"estimator","recommended_price_inr":1000,"whatsapp_hook":"h"}`, 70)
		if err == nil {
			t.Fatal("Run error = nil, want price validation error")
		}
		if !strings.Contains(err.Error(), "5500") && !strings.Contains(err.Error(), "price") {
			t.Errorf("error = %v, want price range context", err)
		}
	})
}

func TestAuditLeadIDFilterAndValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := testStore(t)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<meta name="viewport" content="width=device-width">`)
	}))
	defer site.Close()
	first, err := st.UpsertLead(ctx, store.Lead{Arena: 1, Niche: "tattoo", Name: "First", City: "Goa", Website: site.URL, Status: store.StatusHunted})
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.UpsertLead(ctx, store.Lead{Arena: 1, Niche: "tattoo", Name: "Second", City: "Goa", Website: site.URL, Status: store.StatusHunted})
	if err != nil {
		t.Fatal(err)
	}

	var scraped atomic.Int32
	scrapeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scraped.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"markdown":     map[string]any{"requested": true, "success": true, "data": "# Site"},
			"key_metadata": map[string]any{"credits_consumed": 1},
		})
	}))
	defer scrapeSrv.Close()
	groqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		writeGroqAuditResponse(w, body.Model, `{"arena":1,"leak_score":90,"pain_point":"p","recommended_template":"estimator","recommended_price_inr":6500,"whatsapp_hook":"h"}`)
	}))
	defer groqSrv.Close()

	a, err := NewAuditor(AuditOptions{
		ContextDevAPIKey:  "ctx_test",
		ContextDevBaseURL: scrapeSrv.URL,
		Store:             st,
		Router:            newAuditRouter(t, groqSrv.URL, st),
		Now:               func() time.Time { return time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	summary, err := a.Run(ctx, AuditRequest{LeadID: first.ID, MaxCredits: 5, MinScore: 70})
	if err != nil {
		t.Fatalf("Run single lead error = %v", err)
	}
	if summary.Audited != 1 || len(summary.Leads) != 1 || summary.Leads[0].ID != first.ID {
		t.Errorf("summary = %+v, want only lead %d", summary, first.ID)
	}
	if scraped.Load() != 1 {
		t.Errorf("scrape calls = %d, want 1", scraped.Load())
	}
	other, found, err := st.GetLead(ctx, second.ID)
	if err != nil || !found {
		t.Fatalf("GetLead second: %v %t", err, found)
	}
	if other.Status != store.StatusHunted {
		t.Errorf("second status = %q, want HUNTED untouched", other.Status)
	}

	if _, err := a.Run(ctx, AuditRequest{LeadID: 99999, MaxCredits: 5, MinScore: 70}); err == nil {
		t.Error("missing lead id error = nil, want error")
	}
	if _, err := a.Run(ctx, AuditRequest{MaxCredits: -1, MinScore: 70}); err == nil {
		t.Error("negative max credits error = nil, want error")
	}
	if _, err := a.Run(ctx, AuditRequest{MaxCredits: 5, MinScore: 101}); err == nil {
		t.Error("min score >100 error = nil, want error")
	}
}

func TestNewAuditorValidation(t *testing.T) {
	t.Parallel()
	st := testStore(t)
	router := newAuditRouter(t, "http://127.0.0.1:1", st)
	if _, err := NewAuditor(AuditOptions{ContextDevAPIKey: "", Store: st, Router: router}); err == nil {
		t.Error("missing context.dev key error = nil")
	}
	if _, err := NewAuditor(AuditOptions{ContextDevAPIKey: "k", Store: st}); err == nil {
		t.Error("missing router error = nil")
	}
	cap := -1
	if _, err := NewAuditor(AuditOptions{ContextDevAPIKey: "k", Store: st, Router: router, MonthlyCreditCap: &cap}); err == nil {
		t.Error("negative monthly cap error = nil")
	}
}
