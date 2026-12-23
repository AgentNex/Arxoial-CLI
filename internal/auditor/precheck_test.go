package auditor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/arxoial/arxoial/internal/store"
)

func testStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "auditor-test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func countRequests(handler http.HandlerFunc) (*httptest.Server, *atomic.Int32) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		handler(w, r)
	}))
	return srv, &calls
}

func hasReason(result PrecheckResult, want string) bool {
	for _, reason := range result.Reasons {
		if reason == want {
			return true
		}
	}
	return false
}

func TestPrecheckMissingWebsiteIsHighOpportunityWithoutHTTP(t *testing.T) {
	t.Parallel()
	srv, calls := countRequests(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected HTTP request to %s", r.URL)
	})
	defer srv.Close()

	checker := NewPrechecker(PrecheckOptions{})
	result := checker.Check(context.Background(), store.Lead{Arena: 1, Name: "No Site Studio", City: "Goa"})

	if result.Status != PrecheckStatusMissingWebsite {
		t.Errorf("Status = %q, want %q", result.Status, PrecheckStatusMissingWebsite)
	}
	if !result.HighOpportunity || result.Priority != PriorityHighOpportunity {
		t.Errorf("priority/high = %q/%t, want HIGH_OPPORTUNITY/true", result.Priority, result.HighOpportunity)
	}
	if result.NeedsTeardown {
		t.Error("NeedsTeardown = true, want false for missing website")
	}
	if !hasReason(result, ReasonMissingWebsite) {
		t.Errorf("Reasons = %v, want %s", result.Reasons, ReasonMissingWebsite)
	}
	if calls.Load() != 0 {
		t.Errorf("HTTP calls = %d, want 0", calls.Load())
	}
}

func TestPrecheckLinkInBioProfiles(t *testing.T) {
	t.Parallel()
	srv, calls := countRequests(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected HTTP request to %s", r.URL)
	})
	defer srv.Close()

	urls := []string{
		"https://linktr.ee/goastudio",
		"https://www.taplink.cc/goastudio",
		"https://instagram.com/goastudio",
		"https://www.instagram.com/goastudio/?hl=en",
		"https://linkin.bio/goastudio",
	}
	checker := NewPrechecker(PrecheckOptions{})
	for _, rawURL := range urls {
		result := checker.Check(context.Background(), store.Lead{Arena: 1, Name: "Bio Studio", City: "Goa", Website: rawURL})
		if result.Status != PrecheckStatusLinkInBio {
			t.Errorf("%s: Status = %q, want %q", rawURL, result.Status, PrecheckStatusLinkInBio)
		}
		if !result.HighOpportunity || result.Priority != PriorityHighOpportunity {
			t.Errorf("%s: priority/high = %q/%t", rawURL, result.Priority, result.HighOpportunity)
		}
		if result.NeedsTeardown {
			t.Errorf("%s: NeedsTeardown = true, want false", rawURL)
		}
		if !hasReason(result, ReasonLinkInBio) {
			t.Errorf("%s: Reasons = %v, want %s", rawURL, result.Reasons, ReasonLinkInBio)
		}
	}
	if calls.Load() != 0 {
		t.Errorf("HTTP calls = %d, want 0", calls.Load())
	}
}

func TestPrecheckActiveWebsiteWithViewport(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<!doctype html><html><head><meta name="viewport" content="width=device-width, initial-scale=1"></head><body>ok</body></html>`)
	}))
	defer srv.Close()

	checker := NewPrechecker(PrecheckOptions{})
	result := checker.Check(context.Background(), store.Lead{Arena: 1, Name: "Active Studio", City: "Goa", Website: srv.URL})

	if result.Status != PrecheckStatusActive {
		t.Fatalf("Status = %q, want %q", result.Status, PrecheckStatusActive)
	}
	if !result.NeedsTeardown {
		t.Error("NeedsTeardown = false, want true for active website")
	}
	if result.ViewportMissing {
		t.Error("ViewportMissing = true, want false")
	}
	if result.SlowTTFB {
		t.Error("SlowTTFB = true, want false")
	}
	if result.HighOpportunity {
		t.Errorf("HighOpportunity = true, want false with no leaks; reasons = %v", result.Reasons)
	}
	if result.HTTPStatus != http.StatusOK {
		t.Errorf("HTTPStatus = %d, want 200", result.HTTPStatus)
	}
	if result.TTFBMs < 0 {
		t.Errorf("TTFBMs = %d, want >= 0", result.TTFBMs)
	}
}

func TestPrecheckMissingViewportAndSlowTTFB(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(80 * time.Millisecond)
		_, _ = io.WriteString(w, `<!doctype html><html><head><title>Old Site</title></head><body>no viewport</body></html>`)
	}))
	defer srv.Close()

	checker := NewPrechecker(PrecheckOptions{TTFBThreshold: 20 * time.Millisecond})
	result := checker.Check(context.Background(), store.Lead{Arena: 1, Name: "Old Site", City: "Goa", Website: srv.URL})

	if result.Status != PrecheckStatusActive {
		t.Fatalf("Status = %q, want %q", result.Status, PrecheckStatusActive)
	}
	if !result.NeedsTeardown {
		t.Error("NeedsTeardown = false, want true")
	}
	if !result.ViewportMissing {
		t.Error("ViewportMissing = false, want true")
	}
	if !result.SlowTTFB {
		t.Error("SlowTTFB = false, want true")
	}
	if !result.HighOpportunity || result.Priority != PriorityHighOpportunity {
		t.Errorf("priority/high = %q/%t, want HIGH_OPPORTUNITY/true", result.Priority, result.HighOpportunity)
	}
	if !hasReason(result, ReasonMissingViewport) {
		t.Errorf("Reasons = %v, want %s", result.Reasons, ReasonMissingViewport)
	}
	if !hasReason(result, ReasonSlowTTFB) {
		t.Errorf("Reasons = %v, want %s", result.Reasons, ReasonSlowTTFB)
	}
}

func TestPrecheckHTTPErrorAndBrokenSSL(t *testing.T) {
	t.Parallel()

	httpErrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer httpErrSrv.Close()

	checker := NewPrechecker(PrecheckOptions{Timeout: 2 * time.Second})
	httpResult := checker.Check(context.Background(), store.Lead{Arena: 1, Name: "Down Site", City: "Goa", Website: httpErrSrv.URL})
	if httpResult.Status != PrecheckStatusHTTPError {
		t.Errorf("Status = %q, want %q", httpResult.Status, PrecheckStatusHTTPError)
	}
	if !httpResult.HighOpportunity || httpResult.NeedsTeardown {
		t.Errorf("high/needs = %t/%t, want true/false", httpResult.HighOpportunity, httpResult.NeedsTeardown)
	}
	if httpResult.HTTPStatus != http.StatusInternalServerError {
		t.Errorf("HTTPStatus = %d, want 500", httpResult.HTTPStatus)
	}

	tlsSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	tlsSrv.Config.ErrorLog = log.New(io.Discard, "", 0)
	tlsSrv.StartTLS()
	defer tlsSrv.Close()

	sslResult := checker.Check(context.Background(), store.Lead{Arena: 1, Name: "SSL Site", City: "Goa", Website: tlsSrv.URL})
	if sslResult.Status != PrecheckStatusBrokenSSL {
		t.Errorf("Status = %q, want %q (reasons=%v)", sslResult.Status, PrecheckStatusBrokenSSL, sslResult.Reasons)
	}
	if !sslResult.SSLBroken || !sslResult.HighOpportunity || sslResult.NeedsTeardown {
		t.Errorf("ssl/high/needs = %t/%t/%t, want true/true/false", sslResult.SSLBroken, sslResult.HighOpportunity, sslResult.NeedsTeardown)
	}
}

func TestPrecheckTimeoutIsUnreachable(t *testing.T) {
	t.Parallel()
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-block
	}))
	defer func() {
		close(block)
		srv.Close()
	}()

	checker := NewPrechecker(PrecheckOptions{Timeout: 40 * time.Millisecond})
	result := checker.Check(context.Background(), store.Lead{Arena: 1, Name: "Slow", City: "Goa", Website: srv.URL})
	if result.Status != PrecheckStatusUnreachable {
		t.Errorf("Status = %q, want %q", result.Status, PrecheckStatusUnreachable)
	}
	if !result.HighOpportunity || result.NeedsTeardown {
		t.Errorf("high/needs = %t/%t, want true/false", result.HighOpportunity, result.NeedsTeardown)
	}
	if !hasReason(result, ReasonUnreachable) {
		t.Errorf("Reasons = %v, want %s", result.Reasons, ReasonUnreachable)
	}
}

func TestPrecheckLeadsPersistsAndCapsConcurrency(t *testing.T) {
	t.Parallel()
	const total = 12
	var inFlight, maxInFlight atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			prev := maxInFlight.Load()
			if current <= prev || maxInFlight.CompareAndSwap(prev, current) {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
		_, _ = io.WriteString(w, `<html><head><meta name="viewport" content="width=device-width"></head><body>ok</body></html>`)
	}))
	defer site.Close()

	st := testStore(t)
	ctx := context.Background()
	for i := 0; i < total; i++ {
		website := fmt.Sprintf("%s/site/%d", site.URL, i)
		if i == 0 {
			website = ""
		}
		if i == 1 {
			website = "https://linktr.ee/example"
		}
		_, err := st.UpsertLead(ctx, store.Lead{
			Arena:        1,
			Niche:        "tattoo",
			Name:         fmt.Sprintf("Lead %02d", i),
			City:         "Goa",
			Website:      website,
			Status:       store.StatusHunted,
			PrecheckJSON: `{"contact_priority":true}`,
		})
		if err != nil {
			t.Fatalf("upsert lead %d: %v", i, err)
		}
	}

	summary, err := RunPrecheck(ctx, st, PrecheckOptions{Concurrency: 24}, 0)
	if err != nil {
		t.Fatalf("RunPrecheck error = %v", err)
	}
	if summary.Checked != total {
		t.Errorf("Checked = %d, want %d", summary.Checked, total)
	}
	if summary.HighOpportunity != 2 {
		t.Errorf("HighOpportunity = %d, want 2", summary.HighOpportunity)
	}
	if summary.NeedsTeardown != total-2 {
		t.Errorf("NeedsTeardown = %d, want %d", summary.NeedsTeardown, total-2)
	}
	if max := maxInFlight.Load(); max > 8 || max < 2 {
		t.Errorf("max concurrent requests = %d, want between 2 and 8", max)
	}
	if got := inFlight.Load(); got != 0 {
		t.Errorf("in-flight after run = %d, want 0", got)
	}

	leads, err := st.ListLeadsByStatus(ctx, store.StatusPrechecked)
	if err != nil {
		t.Fatalf("ListLeadsByStatus: %v", err)
	}
	if len(leads) != total {
		t.Fatalf("PRECHECKED leads = %d, want %d", len(leads), total)
	}
	counts, err := st.CountLeadsByStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts[store.StatusHunted] != 0 {
		t.Errorf("HUNTED remaining = %d, want 0", counts[store.StatusHunted])
	}

	first := leads[0]
	result, ok := ParsePrecheck(first.PrecheckJSON)
	if !ok {
		t.Fatalf("ParsePrecheck failed for %q", first.PrecheckJSON)
	}
	if result.Status != PrecheckStatusMissingWebsite || !result.HighOpportunity {
		t.Errorf("first precheck = %+v", result)
	}
	var merged map[string]any
	if err := json.Unmarshal([]byte(first.PrecheckJSON), &merged); err != nil {
		t.Fatalf("precheck_json invalid: %v", err)
	}
	if merged["contact_priority"] != true {
		t.Errorf("existing hunt flag lost: %s", first.PrecheckJSON)
	}
	if merged["priority"] != PriorityHighOpportunity {
		t.Errorf("priority not persisted: %s", first.PrecheckJSON)
	}

	second, _ := ParsePrecheck(leads[1].PrecheckJSON)
	if second.Status != PrecheckStatusLinkInBio {
		t.Errorf("second precheck status = %q, want %q", second.Status, PrecheckStatusLinkInBio)
	}
	third, _ := ParsePrecheck(leads[2].PrecheckJSON)
	if third.Status != PrecheckStatusActive || !third.NeedsTeardown {
		t.Errorf("third precheck = %+v", third)
	}
}

func TestRunPrecheckSingleLeadAndValidation(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<meta name="viewport" content="width=device-width">`)
	}))
	defer srv.Close()

	st := testStore(t)
	ctx := context.Background()
	first, err := st.UpsertLead(ctx, store.Lead{Arena: 1, Name: "First", City: "Goa", Website: srv.URL, Status: store.StatusHunted})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.UpsertLead(ctx, store.Lead{Arena: 1, Name: "Second", City: "Goa", Website: "", Status: store.StatusHunted})
	if err != nil {
		t.Fatal(err)
	}

	summary, err := RunPrecheck(ctx, st, PrecheckOptions{}, first.ID)
	if err != nil {
		t.Fatalf("RunPrecheck single lead error = %v", err)
	}
	if summary.Checked != 1 {
		t.Errorf("Checked = %d, want 1", summary.Checked)
	}
	lead, found, err := st.GetLead(ctx, first.ID)
	if err != nil || !found {
		t.Fatalf("GetLead = found %t err %v", found, err)
	}
	if lead.Status != store.StatusPrechecked {
		t.Errorf("first status = %q, want PRECHECKED", lead.Status)
	}
	second, err := st.ListLeadsByStatus(ctx, store.StatusHunted)
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != 1 || second[0].Name != "Second" {
		t.Errorf("other HUNTED leads = %+v, want Second untouched", second)
	}

	if _, err := RunPrecheck(ctx, st, PrecheckOptions{}, 99999); err == nil {
		t.Error("RunPrecheck missing lead error = nil, want error")
	}
	if _, err := RunPrecheck(ctx, st, PrecheckOptions{Concurrency: -1}, 0); err == nil {
		t.Error("RunPrecheck negative concurrency error = nil, want error")
	}
}

func TestMergePrecheckJSONPreservesHuntFlags(t *testing.T) {
	t.Parallel()
	merged := MergePrecheckJSON(`{"website_missing":true,"snippet":"x"}`, PrecheckResult{
		Status:          PrecheckStatusMissingWebsite,
		Priority:        PriorityHighOpportunity,
		HighOpportunity: true,
		Reasons:         []string{ReasonMissingWebsite},
	})
	var decoded map[string]any
	if err := json.Unmarshal([]byte(merged), &decoded); err != nil {
		t.Fatalf("merged JSON invalid: %v", err)
	}
	if decoded["website_missing"] != true || decoded["snippet"] != "x" {
		t.Errorf("hunt flags lost: %s", merged)
	}
	if decoded["priority"] != PriorityHighOpportunity {
		t.Errorf("priority missing: %s", merged)
	}
	if decoded["reasons"] == nil {
		t.Errorf("reasons missing: %s", merged)
	}
	if strings.Contains(merged, "null") {
		// optional omitempty fields should not produce noisy nulls
		t.Logf("merged JSON: %s", merged)
	}
}
