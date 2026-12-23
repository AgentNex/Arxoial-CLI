package hunter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/arxoial/arxoial/internal/store"
)

var webTestNow = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

func TestBuildWebQuery(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		arena  int
		city   string
		niche  string
		wanted []string
	}{
		{
			name:   "arena 1",
			arena:  1,
			city:   "Assagao, Goa",
			niche:  "bridal makeup",
			wanted: []string{`"bridal makeup"`, `"Assagao, Goa`},
		},
		{
			name:   "arena 2",
			arena:  2,
			city:   "Mumbai",
			niche:  "D2C bakery",
			wanted: []string{`"D2C bakery"`, "Mumbai", "linktr.ee", "instagram.com", "India"},
		},
		{
			name:   "arena 3",
			arena:  3,
			city:   "Bangalore",
			niche:  "Indian SaaS",
			wanted: []string{`"Indian SaaS"`, "Bangalore", "SaaS", "agency", "India"},
		},
		{
			name:   "arena 4",
			arena:  4,
			city:   "Pune",
			niche:  "fitness coach",
			wanted: []string{`"fitness coach"`, "Pune", "D2C", "brand", "India"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query := BuildWebQuery(tt.arena, tt.city, tt.niche)
			if query == "" {
				t.Fatal("BuildWebQuery() = empty")
			}
			if len(query) > 500 {
				t.Errorf("query length = %d, want <= 500", len(query))
			}
			for _, want := range tt.wanted {
				if !strings.Contains(query, want) {
					t.Errorf("query missing %q:\n%s", want, query)
				}
			}
		})
	}
}

func TestWebHunter_HuntAndCreditLedger(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)

	var (
		gotPath string
		gotAuth string
		gotBody struct {
			Query string `json:"query"`
			Index struct {
				ID string `json:"id"`
			} `json:"index"`
			Limit int `json:"limit"`
		}
		calls atomic.Int32
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decoding body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{
			"results": [
				{
					"url": "https://linktr.ee/goabakery",
					"title": "Goa Bakery | Linktree",
					"description": "Artisanal breads and cakes in Goa. Order on WhatsApp.",
					"relevance": "high"
				},
				{
					"url": "https://linktr.ee/goabakery/",
					"title": "Goa Bakery Duplicate",
					"description": "Duplicate URL result"
				},
				{
					"url": "https://instagram.com/goabakery",
					"title": "Goa Bakery (@goabakery) • Instagram photos and videos",
					"description": "Cakes and bakes"
				},
				{
					"url": "https://third.example/cakes",
					"title": "Third Bakery",
					"description": "Cake shop"
				}
			],
			"next_cursor": null,
			"key_metadata": {"credits_consumed": 2, "credits_remaining": 948},
			"request_id": "req_test"
		}`)
	}))
	defer server.Close()

	wh, err := NewWebHunter(WebOptions{
		APIKey:           "ctx_test",
		BaseURL:          server.URL,
		Store:            st,
		Now:              func() time.Time { return webTestNow },
		MonthlyCreditCap: intPtr(950),
	})
	if err != nil {
		t.Fatalf("NewWebHunter() error = %v", err)
	}

	result, err := wh.Hunt(context.Background(), WebRequest{
		Arena: 2,
		City:  "Goa",
		Niche: "artisanal bakery",
		Limit: 25,
	})
	if err != nil {
		t.Fatalf("Hunt() error = %v", err)
	}
	if calls.Load() != 1 {
		t.Errorf("HTTP calls = %d, want 1", calls.Load())
	}
	if gotPath != "/search" {
		t.Errorf("path = %q, want /search", gotPath)
	}
	if gotAuth != "Bearer ctx_test" {
		t.Errorf("Authorization = %q, want Bearer ctx_test", gotAuth)
	}
	if gotBody.Index.ID != "web" || gotBody.Limit != 25 {
		t.Errorf("request body = %+v, want index web limit 25", gotBody)
	}
	if !strings.Contains(gotBody.Query, "artisanal bakery") || !strings.Contains(gotBody.Query, "Goa") {
		t.Errorf("query = %q, want city and niche", gotBody.Query)
	}

	if result.Source != "web" || result.Arena != 2 || result.City != "Goa" || result.Niche != "artisanal bakery" {
		t.Errorf("result metadata = %+v", result)
	}
	if result.Count != 3 || len(result.Leads) != 3 {
		t.Fatalf("Count/Leads = %d/%d, want 3 unique leads", result.Count, len(result.Leads))
	}
	if result.Deduplicated != 1 {
		t.Errorf("Deduplicated = %d, want 1 duplicate URL", result.Deduplicated)
	}
	if result.CreditsUsed != 2 || result.CreditsRemaining != 948 || result.CreditCap != 950 {
		t.Errorf("credits used/remaining/cap = %d/%d/%d, want 2/948/950", result.CreditsUsed, result.CreditsRemaining, result.CreditCap)
	}
	if result.BBox != nil {
		t.Errorf("BBox = %+v, want nil for web hunt", result.BBox)
	}

	used, err := st.CreditsUsed(context.Background(), store.ProviderContextDev, store.MonthKey(webTestNow))
	if err != nil {
		t.Fatalf("CreditsUsed() error = %v", err)
	}
	if used != 2 {
		t.Errorf("credit ledger used = %d, want exact credits_consumed 2", used)
	}

	byName := make(map[string]store.Lead)
	for _, lead := range result.Leads {
		byName[lead.Name] = lead
		if lead.Status != store.StatusHunted || lead.Source != "web" || lead.Arena != 2 || lead.City != "Goa" || lead.Niche != "artisanal bakery" {
			t.Errorf("lead metadata = %+v", lead)
		}
		if lead.ID <= 0 {
			t.Errorf("%s ID = %d, want persisted id", lead.Name, lead.ID)
		}
	}
	linktree, ok := byName["Goa Bakery"]
	if !ok {
		t.Fatalf("cleaned Linktree title not found; names = %v", mapKeys(byName))
	}
	if linktree.Website != "https://linktr.ee/goabakery" {
		t.Errorf("Linktree website = %q", linktree.Website)
	}
	flags := decodePrecheck(t, linktree.PrecheckJSON)
	if !strings.Contains(flags["snippet"].(string), "Artisanal breads") {
		t.Errorf("Linktree snippet = %v", flags["snippet"])
	}
	if flags["website_missing"] != false {
		t.Errorf("Linktree website_missing = %v, want false (URL exists)", flags["website_missing"])
	}

	ig, ok := byName["Goa Bakery"]
	if ok {
		// Instagram and Linktree results may share titles; disambiguation must
		// keep both rows instead of overwriting one another.
		_ = ig
	}
	igFound := false
	for _, lead := range result.Leads {
		if lead.Website == "https://instagram.com/goabakery" {
			igFound = true
			if lead.Instagram != "@goabakery" {
				t.Errorf("Instagram handle = %q, want @goabakery", lead.Instagram)
			}
		}
	}
	if !igFound {
		t.Errorf("Instagram result not persisted; leads = %+v", result.Leads)
	}

	// Second identical hunt must upsert not duplicate rows and log new credits.
	second, err := wh.Hunt(context.Background(), WebRequest{
		Arena: 2,
		City:  "Goa",
		Niche: "artisanal bakery",
		Limit: 25,
	})
	if err != nil {
		t.Fatalf("second Hunt() error = %v", err)
	}
	if second.Count != 3 {
		t.Errorf("second Count = %d, want 3", second.Count)
	}
	counts, err := st.CountLeadsByStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if counts[store.StatusHunted] != 3 {
		t.Errorf("stored HUNTED = %d, want 3 (SQLite dedupe)", counts[store.StatusHunted])
	}
	usedAgain, err := st.CreditsUsed(context.Background(), store.ProviderContextDev, store.MonthKey(webTestNow))
	if err != nil {
		t.Fatal(err)
	}
	if usedAgain != 4 {
		t.Errorf("ledger after second hunt = %d, want 4", usedAgain)
	}
}

func mapKeys(m map[string]store.Lead) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestWebHunter_BudgetAbortBeforeHTTP(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	month := store.MonthKey(webTestNow)
	if err := st.AddCreditUsage(context.Background(), store.ProviderContextDev, "seed", 949, month); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		t.Error("Context.dev was called despite budget being exceeded")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	wh, err := NewWebHunter(WebOptions{
		APIKey:           "ctx_test",
		BaseURL:          server.URL,
		Store:            st,
		Now:              func() time.Time { return webTestNow },
		MonthlyCreditCap: intPtr(950),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = wh.Hunt(context.Background(), WebRequest{
		Arena: 2,
		City:  "Mumbai",
		Niche: "D2C shop",
		Limit: 20, // ceil(20/10) = 2 credits; 949 + 2 > 950
	})
	if err == nil {
		t.Fatal("Hunt() error = nil, want budget exceeded error")
	}
	if !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("error = %v, want errors.Is ErrBudgetExceeded", err)
	}
	var budgetErr *BudgetExceededError
	if !errors.As(err, &budgetErr) {
		t.Fatalf("error type = %T, want *BudgetExceededError", err)
	}
	if budgetErr.Used != 949 || budgetErr.Cap != 950 || budgetErr.Requested != 2 || budgetErr.MonthKey != month {
		t.Errorf("BudgetExceededError = %+v", budgetErr)
	}
	if calls.Load() != 0 {
		t.Errorf("HTTP calls = %d, want 0", calls.Load())
	}
	used, err := st.CreditsUsed(context.Background(), store.ProviderContextDev, month)
	if err != nil {
		t.Fatal(err)
	}
	if used != 949 {
		t.Errorf("ledger used = %d, want unchanged 949", used)
	}
}

func TestWebHunter_BudgetAllowsExactRemaining(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	month := store.MonthKey(webTestNow)
	if err := st.AddCreditUsage(context.Background(), store.ProviderContextDev, "seed", 949, month); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"results":[{"url":"https://ok.example","title":"OK Lead"}],"key_metadata":{"credits_consumed":1,"credits_remaining":0}}`)
	}))
	defer server.Close()
	wh, err := NewWebHunter(WebOptions{
		APIKey:           "ctx",
		BaseURL:          server.URL,
		Store:            st,
		Now:              func() time.Time { return webTestNow },
		MonthlyCreditCap: intPtr(950),
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := wh.Hunt(context.Background(), WebRequest{Arena: 2, City: "Goa", Niche: "bakery", Limit: 10})
	if err != nil {
		t.Fatalf("Hunt() error = %v, want exact remaining budget allowed", err)
	}
	if result.CreditsUsed != 1 || result.CreditsRemaining != 0 {
		t.Errorf("credits = %d/%d, want 1/0", result.CreditsUsed, result.CreditsRemaining)
	}
	used, err := st.CreditsUsed(context.Background(), store.ProviderContextDev, month)
	if err != nil {
		t.Fatal(err)
	}
	if used != 950 {
		t.Errorf("ledger used = %d, want 950", used)
	}
}

func TestWebHunter_ZeroCapBlocksAllCalls(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("HTTP call made with zero credit cap")
	}))
	defer server.Close()
	wh, err := NewWebHunter(WebOptions{
		APIKey:           "ctx",
		BaseURL:          server.URL,
		Store:            st,
		Now:              func() time.Time { return webTestNow },
		MonthlyCreditCap: intPtr(0),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = wh.Hunt(context.Background(), WebRequest{Arena: 2, City: "Goa", Niche: "cafe", Limit: 1})
	if !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("error = %v, want ErrBudgetExceeded", err)
	}
}

func TestWebHunter_ExactCreditsFromMetadataAndFallback(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		body       string
		wantCredit int
		wantCount  int
	}{
		{
			name:       "metadata wins",
			body:       `{"results":[{"url":"https://a.example","title":"A"}],"key_metadata":{"credits_consumed":3,"credits_remaining":500}}`,
			wantCredit: 3,
			wantCount:  1,
		},
		{
			name:       "fallback ceil results per 10",
			body:       `{"results":[{"url":"https://a.example/1","title":"A1"},{"url":"https://a.example/2","title":"A2"},{"url":"https://a.example/3","title":"A3"},{"url":"https://a.example/4","title":"A4"},{"url":"https://a.example/5","title":"A5"},{"url":"https://a.example/6","title":"A6"},{"url":"https://a.example/7","title":"A7"},{"url":"https://a.example/8","title":"A8"},{"url":"https://a.example/9","title":"A9"},{"url":"https://a.example/10","title":"A10"},{"url":"https://a.example/11","title":"A11"}]}`,
			wantCredit: 2,
			wantCount:  11,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := newTestStore(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, tt.body)
			}))
			defer server.Close()
			wh, err := NewWebHunter(WebOptions{
				APIKey:           "ctx",
				BaseURL:          server.URL,
				Store:            st,
				Now:              func() time.Time { return webTestNow },
				MonthlyCreditCap: intPtr(950),
			})
			if err != nil {
				t.Fatal(err)
			}
			result, err := wh.Hunt(context.Background(), WebRequest{Arena: 3, City: "Bangalore", Niche: "SaaS", Limit: 15})
			if err != nil {
				t.Fatal(err)
			}
			if result.CreditsUsed != tt.wantCredit {
				t.Errorf("CreditsUsed = %d, want %d", result.CreditsUsed, tt.wantCredit)
			}
			if result.Count != tt.wantCount {
				t.Errorf("Count = %d, want %d", result.Count, tt.wantCount)
			}
			if result.CreditCap != 950 {
				t.Errorf("CreditCap = %d, want 950", result.CreditCap)
			}
			used, err := st.CreditsUsed(context.Background(), store.ProviderContextDev, store.MonthKey(webTestNow))
			if err != nil {
				t.Fatal(err)
			}
			if used != tt.wantCredit {
				t.Errorf("ledger = %d, want %d", used, tt.wantCredit)
			}
		})
	}
}

func TestWebHunter_HTTPErrorDoesNotChargeLedger(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error_code":"RATE_LIMITED","message":"slow down"}`)
	}))
	defer server.Close()
	wh, err := NewWebHunter(WebOptions{
		APIKey:           "ctx",
		BaseURL:          server.URL,
		Store:            st,
		Now:              func() time.Time { return webTestNow },
		MonthlyCreditCap: intPtr(950),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = wh.Hunt(context.Background(), WebRequest{Arena: 3, City: "Bangalore", Niche: "SaaS", Limit: 10})
	if err == nil {
		t.Fatal("Hunt() error = nil, want HTTP error")
	}
	if !strings.Contains(err.Error(), "429") {
		t.Errorf("error = %q, want status 429", err)
	}
	used, err := st.CreditsUsed(context.Background(), store.ProviderContextDev, store.MonthKey(webTestNow))
	if err != nil {
		t.Fatal(err)
	}
	if used != 0 {
		t.Errorf("ledger used = %d, want 0 after failed search", used)
	}
}

func TestWebHunter_Validation(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	if _, err := NewWebHunter(WebOptions{Store: st}); err == nil {
		t.Error("NewWebHunter() missing key error = nil")
	}
	if _, err := NewWebHunter(WebOptions{APIKey: "ctx"}); err == nil {
		t.Error("NewWebHunter() missing store error = nil")
	}
	wh, err := NewWebHunter(WebOptions{
		APIKey:           "ctx",
		BaseURL:          "http://127.0.0.1:1",
		Store:            st,
		Now:              func() time.Time { return webTestNow },
		MonthlyCreditCap: intPtr(950),
	})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		req  WebRequest
	}{
		{name: "arena 0", req: WebRequest{Arena: 0, City: "Goa", Niche: "cafe", Limit: 10}},
		{name: "arena 5", req: WebRequest{Arena: 5, City: "Goa", Niche: "cafe", Limit: 10}},
		{name: "missing city", req: WebRequest{Arena: 2, City: "", Niche: "cafe", Limit: 10}},
		{name: "missing niche", req: WebRequest{Arena: 2, City: "Goa", Niche: "", Limit: 10}},
		{name: "negative limit", req: WebRequest{Arena: 2, City: "Goa", Niche: "cafe", Limit: -1}},
		{name: "limit too high", req: WebRequest{Arena: 2, City: "Goa", Niche: "cafe", Limit: 101}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := wh.Hunt(context.Background(), tt.req); err == nil {
				t.Fatalf("Hunt(%+v) error = nil, want validation error", tt.req)
			}
		})
	}
}

func TestWebHunter_DefaultLimitAndCap(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	var gotLimit int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Limit int `json:"limit"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotLimit = body.Limit
		_, _ = io.WriteString(w, `{"results":[],"key_metadata":{"credits_consumed":0,"credits_remaining":950}}`)
	}))
	defer server.Close()
	wh, err := NewWebHunter(WebOptions{
		APIKey:  "ctx",
		BaseURL: server.URL,
		Store:   st,
		Now:     func() time.Time { return webTestNow },
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := wh.Hunt(context.Background(), WebRequest{Arena: 2, City: "Goa", Niche: "cafe"})
	if err != nil {
		t.Fatal(err)
	}
	if gotLimit != DefaultLimit {
		t.Errorf("default request limit = %d, want %d", gotLimit, DefaultLimit)
	}
	if result.CreditCap != DefaultMonthlyCreditCap {
		t.Errorf("default CreditCap = %d, want %d", result.CreditCap, DefaultMonthlyCreditCap)
	}
	if result.Count != 0 || len(result.Leads) != 0 {
		t.Errorf("Count/Leads = %d/%d, want 0/0", result.Count, len(result.Leads))
	}
	if result.Leads == nil {
		t.Errorf("Leads = nil, want empty slice")
	}
}
