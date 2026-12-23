// Package auditor implements arxoial's 0-credit HTTP pre-checker and the
// Context.dev Scrape + Groq leak-audit pipeline.
package auditor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/arxoial/arxoial/internal/store"
)

const (
	// DefaultPrecheckTimeout is the native Go HTTP timeout for Stage 1 checks.
	DefaultPrecheckTimeout = 5 * time.Second
	// DefaultTTFBThreshold flags pages whose time-to-first-byte exceeds 2.5s.
	DefaultTTFBThreshold = 2500 * time.Millisecond
	// MaxPrecheckConcurrency is the hard cap on concurrent pre-check requests.
	MaxPrecheckConcurrency = 8

	PrecheckStatusMissingWebsite = "MISSING_WEBSITE"
	PrecheckStatusLinkInBio      = "LINK_IN_BIO"
	PrecheckStatusActive         = "ACTIVE"
	PrecheckStatusHTTPError      = "HTTP_ERROR"
	PrecheckStatusBrokenSSL      = "BROKEN_SSL"
	PrecheckStatusUnreachable    = "UNREACHABLE"

	PriorityHighOpportunity = "HIGH_OPPORTUNITY"
	PriorityStandard        = "STANDARD"

	ReasonMissingWebsite  = "missing_website"
	ReasonLinkInBio       = "link_in_bio"
	ReasonBrokenSSL       = "broken_ssl"
	ReasonUnreachable     = "unreachable"
	ReasonSlowTTFB        = "slow_ttfb"
	ReasonMissingViewport = "missing_viewport"
)

const maxPrecheckBodyBytes = 512 * 1024

var viewportMetaRE = regexp.MustCompile(`(?is)<meta\b[^>]*\bname\s*=\s*["']?viewport\b`)

// PrecheckResult is the Stage 1 finding persisted in leads.precheck_json.
type PrecheckResult struct {
	Status          string   `json:"status,omitempty"`
	Priority        string   `json:"priority,omitempty"`
	HighOpportunity bool     `json:"high_opportunity"`
	NeedsTeardown   bool     `json:"needs_teardown"`
	Reasons         []string `json:"reasons"`
	Website         string   `json:"website,omitempty"`
	HTTPStatus      int      `json:"http_status,omitempty"`
	TTFBMs          int64    `json:"ttfb_ms,omitempty"`
	ViewportMissing bool     `json:"viewport_missing,omitempty"`
	SlowTTFB        bool     `json:"slow_ttfb,omitempty"`
	SSLBroken       bool     `json:"ssl_broken,omitempty"`
	CheckedAt       string   `json:"checked_at,omitempty"`
}

// PrecheckOptions configures the Stage 1 pre-checker.
type PrecheckOptions struct {
	HTTPClient    *http.Client
	Timeout       time.Duration
	TTFBThreshold time.Duration
	Concurrency   int
	Now           func() time.Time
}

// Prechecker checks leads using pure Go net/http and spends zero Context.dev
// credits.
type Prechecker struct {
	client        *http.Client
	ttfbThreshold time.Duration
	concurrency   int
	now           func() time.Time
}

// PrecheckSummary reports aggregate Stage 1 findings.
type PrecheckSummary struct {
	Checked         int     `json:"checked"`
	HighOpportunity int     `json:"high_opportunity"`
	NeedsTeardown   int     `json:"needs_teardown"`
	LeadIDs         []int64 `json:"lead_ids"`
}

// NewPrechecker builds a Prechecker with safe defaults.
func NewPrechecker(opts PrecheckOptions) *Prechecker {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultPrecheckTimeout
	}
	threshold := opts.TTFBThreshold
	if threshold <= 0 {
		threshold = DefaultTTFBThreshold
	}
	concurrency := opts.Concurrency
	if concurrency <= 0 || concurrency > MaxPrecheckConcurrency {
		concurrency = MaxPrecheckConcurrency
	}
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Prechecker{
		client:        client,
		ttfbThreshold: threshold,
		concurrency:   concurrency,
		now:           now,
	}
}

// Check inspects one lead's website (or lack of one) for zero Context.dev
// credits. It never returns an error; failures become findings.
func (p *Prechecker) Check(ctx context.Context, lead store.Lead) PrecheckResult {
	if ctx == nil {
		ctx = context.Background()
	}
	if p == nil {
		p = NewPrechecker(PrecheckOptions{})
	}
	result := PrecheckResult{
		Reasons:   make([]string, 0),
		Website:   strings.TrimSpace(lead.Website),
		CheckedAt: p.now().UTC().Format(time.RFC3339Nano),
	}

	if result.Website == "" {
		result.Status = PrecheckStatusMissingWebsite
		result.Priority = PriorityHighOpportunity
		result.HighOpportunity = true
		result.Reasons = append(result.Reasons, ReasonMissingWebsite)
		return result
	}

	if isLinkInBioURL(result.Website) {
		result.Status = PrecheckStatusLinkInBio
		result.Priority = PriorityHighOpportunity
		result.HighOpportunity = true
		result.Reasons = append(result.Reasons, ReasonLinkInBio)
		return result
	}

	target := ensureHTTPScheme(result.Website)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		result.Status = PrecheckStatusUnreachable
		result.Priority = PriorityHighOpportunity
		result.HighOpportunity = true
		result.Reasons = append(result.Reasons, ReasonUnreachable)
		return result
	}
	req.Header.Set("User-Agent", "arxoial/0.4 (+https://github.com/AgentNex/Arxoial-CLI)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")

	start := time.Now()
	resp, err := p.client.Do(req)
	ttfb := time.Since(start)
	if err != nil {
		if isSSLError(err) {
			result.Status = PrecheckStatusBrokenSSL
			result.SSLBroken = true
			result.Reasons = append(result.Reasons, ReasonBrokenSSL)
		} else {
			result.Status = PrecheckStatusUnreachable
			result.Reasons = append(result.Reasons, ReasonUnreachable)
		}
		result.Priority = PriorityHighOpportunity
		result.HighOpportunity = true
		result.TTFBMs = ttfb.Milliseconds()
		return result
	}
	defer func() { _ = resp.Body.Close() }()

	result.HTTPStatus = resp.StatusCode
	result.TTFBMs = ttfb.Milliseconds()
	if ttfb > p.ttfbThreshold {
		result.SlowTTFB = true
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		result.Status = PrecheckStatusHTTPError
		result.Priority = PriorityHighOpportunity
		result.HighOpportunity = true
		result.Reasons = append(result.Reasons, fmt.Sprintf("http_%d", resp.StatusCode))
		return result
	}

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxPrecheckBodyBytes))
	if readErr != nil && len(body) == 0 {
		result.Status = PrecheckStatusUnreachable
		result.Priority = PriorityHighOpportunity
		result.HighOpportunity = true
		result.Reasons = append(result.Reasons, ReasonUnreachable)
		return result
	}

	result.Status = PrecheckStatusActive
	result.NeedsTeardown = true
	if result.SlowTTFB {
		result.Reasons = append(result.Reasons, ReasonSlowTTFB)
	}
	if !viewportMetaRE.Match(body) {
		result.ViewportMissing = true
		result.Reasons = append(result.Reasons, ReasonMissingViewport)
	}
	if len(result.Reasons) > 0 {
		result.Priority = PriorityHighOpportunity
		result.HighOpportunity = true
	} else {
		result.Priority = PriorityStandard
	}
	return result
}

// RunPrecheck pre-checks HUNTED leads concurrently (up to 8 goroutines) and
// persists each finding in precheck_json while moving the lead to PRECHECKED.
// When leadID is positive only that HUNTED lead is checked.
func RunPrecheck(ctx context.Context, st *store.Store, opts PrecheckOptions, leadID int64) (PrecheckSummary, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if st == nil {
		return PrecheckSummary{}, errors.New("store is required for precheck")
	}
	if leadID < 0 {
		return PrecheckSummary{}, fmt.Errorf("lead_id must be non-negative, got %d", leadID)
	}
	if opts.Concurrency < 0 {
		return PrecheckSummary{}, fmt.Errorf("concurrency must be positive, got %d", opts.Concurrency)
	}
	if opts.Timeout < 0 {
		return PrecheckSummary{}, fmt.Errorf("timeout must be positive, got %s", opts.Timeout)
	}
	if opts.TTFBThreshold < 0 {
		return PrecheckSummary{}, fmt.Errorf("ttfb threshold must be positive, got %s", opts.TTFBThreshold)
	}

	var leads []store.Lead
	if leadID > 0 {
		lead, found, err := st.GetLead(ctx, leadID)
		if err != nil {
			return PrecheckSummary{}, err
		}
		if !found {
			return PrecheckSummary{}, fmt.Errorf("lead %d not found", leadID)
		}
		if lead.Status != store.StatusHunted {
			return PrecheckSummary{}, fmt.Errorf("lead %d has status %s, want %s", leadID, lead.Status, store.StatusHunted)
		}
		leads = append(leads, lead)
	} else {
		var err error
		leads, err = st.ListLeadsByStatus(ctx, store.StatusHunted)
		if err != nil {
			return PrecheckSummary{}, err
		}
	}

	summary := PrecheckSummary{
		Checked: len(leads),
		LeadIDs: make([]int64, 0, len(leads)),
	}
	if len(leads) == 0 {
		return summary, nil
	}

	checker := NewPrechecker(opts)
	workers := checker.concurrency
	if workers > len(leads) {
		workers = len(leads)
	}

	type job struct {
		index int
		lead  store.Lead
	}
	type checkOutcome struct {
		leadID int64
		result PrecheckResult
		err    error
	}

	jobs := make(chan job)
	outcomes := make([]checkOutcome, len(leads))
	var wg sync.WaitGroup

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				if err := ctx.Err(); err != nil {
					outcomes[j.index] = checkOutcome{leadID: j.lead.ID, err: err}
					continue
				}
				result := checker.Check(ctx, j.lead)
				merged := MergePrecheckJSON(j.lead.PrecheckJSON, result)
				err := st.UpdateLeadPrecheck(ctx, j.lead.ID, merged, store.StatusPrechecked)
				outcomes[j.index] = checkOutcome{leadID: j.lead.ID, result: result, err: err}
			}
		}()
	}

	for i, lead := range leads {
		jobs <- job{index: i, lead: lead}
	}
	close(jobs)
	wg.Wait()

	sort.Slice(outcomes, func(i, j int) bool { return outcomes[i].leadID < outcomes[j].leadID })
	for _, outcome := range outcomes {
		if outcome.err != nil {
			return summary, fmt.Errorf("prechecking lead %d: %w", outcome.leadID, outcome.err)
		}
		if outcome.result.HighOpportunity {
			summary.HighOpportunity++
		}
		if outcome.result.NeedsTeardown {
			summary.NeedsTeardown++
		}
		summary.LeadIDs = append(summary.LeadIDs, outcome.leadID)
	}
	return summary, nil
}

// ParsePrecheck decodes precheck_json. The boolean is false when the payload
// is not a Stage 1 precheck result.
func ParsePrecheck(raw string) (PrecheckResult, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return PrecheckResult{}, false
	}
	var result PrecheckResult
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return PrecheckResult{}, false
	}
	if strings.TrimSpace(result.Status) == "" {
		return PrecheckResult{}, false
	}
	if result.Reasons == nil {
		result.Reasons = make([]string, 0)
	}
	return result, true
}

// MergePrecheckJSON preserves hunt-time flags in existing while overlaying the
// Stage 1 precheck result.
func MergePrecheckJSON(existing string, result PrecheckResult) string {
	merged := make(map[string]any)
	if trimmed := strings.TrimSpace(existing); trimmed != "" {
		_ = json.Unmarshal([]byte(trimmed), &merged)
	}
	if merged == nil {
		merged = make(map[string]any)
	}
	if result.Reasons == nil {
		result.Reasons = make([]string, 0)
	}
	data, err := json.Marshal(result)
	if err != nil {
		return "{}"
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		return "{}"
	}
	for key, value := range fields {
		merged[key] = value
	}
	out, err := json.Marshal(merged)
	if err != nil {
		return "{}"
	}
	return string(out)
}

// MergePrecheckMap returns a copy of raw with key set to value, preserving all
// other precheck fields.
func MergePrecheckMap(raw string, updates map[string]any) string {
	merged := make(map[string]any)
	if trimmed := strings.TrimSpace(raw); trimmed != "" {
		_ = json.Unmarshal([]byte(trimmed), &merged)
	}
	if merged == nil {
		merged = make(map[string]any)
	}
	for key, value := range updates {
		merged[key] = value
	}
	out, err := json.Marshal(merged)
	if err != nil {
		return "{}"
	}
	return string(out)
}

func ensureHTTPScheme(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return raw
	}
	if strings.HasPrefix(raw, "//") {
		return "https:" + raw
	}
	if !strings.Contains(raw, "://") {
		return "https://" + raw
	}
	return raw
}

var linkInBioDomains = []string{
	"linktr.ee",
	"linkin.bio",
	"taplink.cc",
	"taplink.ws",
	"beacons.ai",
	"bio.link",
	"stan.store",
	"solo.to",
	"allmylinks.com",
	"instagram.com",
	"instagr.am",
	"www.instagram.com",
}

func isLinkInBioURL(raw string) bool {
	u, err := url.Parse(ensureHTTPScheme(raw))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return false
	}
	host = strings.TrimPrefix(host, "www.")
	for _, domain := range linkInBioDomains {
		domain = strings.TrimPrefix(domain, "www.")
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

func isSSLError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	for _, marker := range []string{"x509", "tls:", "certificate", "ssl"} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}
