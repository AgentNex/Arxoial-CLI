package hunter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/arxoial/arxoial/internal/store"
)

// WebOptions configures the Context.dev web-hunter.
type WebOptions struct {
	APIKey           string
	BaseURL          string
	Store            *store.Store
	HTTPClient       *http.Client
	Now              func() time.Time
	MonthlyCreditCap *int
}

// WebHunter finds Indian prospects through Context.dev Web Search while
// enforcing a strict monthly credit budget recorded in SQLite.
type WebHunter struct {
	apiKey  string
	baseURL string
	store   *store.Store
	client  *http.Client
	now     func() time.Time
	cap     int
}

// WebRequest describes one web hunt.
type WebRequest struct {
	Arena int
	City  string
	Niche string
	Limit int
}

// NewWebHunter builds a WebHunter.
func NewWebHunter(opts WebOptions) (*WebHunter, error) {
	apiKey := strings.TrimSpace(opts.APIKey)
	if apiKey == "" {
		return nil, errors.New("context.dev api key is required")
	}
	if opts.Store == nil {
		return nil, errors.New("store is required for context.dev credit tracking")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultContextDevBaseURL
	}
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	creditCap := DefaultMonthlyCreditCap
	if opts.MonthlyCreditCap != nil {
		creditCap = *opts.MonthlyCreditCap
	}
	if creditCap < 0 {
		return nil, fmt.Errorf("monthly credit cap must be non-negative, got %d", creditCap)
	}
	return &WebHunter{
		apiKey:  apiKey,
		baseURL: baseURL,
		store:   opts.Store,
		client:  client,
		now:     now,
		cap:     creditCap,
	}, nil
}

// BuildWebQuery composes a targeted Indian search query for the arena. The
// result is capped at 500 characters to satisfy Context.dev's query limit.
func BuildWebQuery(arena int, city, niche string) string {
	city = strings.TrimSpace(city)
	niche = strings.TrimSpace(niche)
	location := city
	if location != "" && !strings.Contains(strings.ToLower(location), "india") {
		location += ", India"
	}

	var query string
	switch arena {
	case 1:
		query = fmt.Sprintf(`"%s" "%s" (portfolio OR "book now" OR studio)`, niche, location)
	case 2:
		query = fmt.Sprintf(`"%s" "%s" (linktr.ee OR linkin.bio OR instagram.com) (shop OR order OR menu)`, niche, location)
	case 3:
		query = fmt.Sprintf(`"%s" "%s" (SaaS OR agency OR "web agency") (pricing OR "case study" OR portfolio)`, niche, location)
	case 4:
		query = fmt.Sprintf(`"%s" "%s" ("D2C" OR brand OR shopify) (collection OR catalog OR shop)`, niche, location)
	default:
		query = fmt.Sprintf(`"%s" "%s" India`, niche, location)
	}
	runes := []rune(query)
	if len(runes) > 500 {
		query = string(runes[:500])
	}
	return query
}

type searchRequest struct {
	Query string `json:"query"`
	Index struct {
		ID string `json:"id"`
	} `json:"index"`
	Limit int `json:"limit"`
}

type searchResponse struct {
	Results []struct {
		URL         string `json:"url"`
		Title       string `json:"title"`
		Description string `json:"description"`
		Relevance   string `json:"relevance"`
	} `json:"results"`
	NextCursor  any    `json:"next_cursor"`
	RequestID   string `json:"request_id"`
	KeyMetadata *struct {
		CreditsConsumed  *int `json:"credits_consumed"`
		CreditsRemaining *int `json:"credits_remaining"`
	} `json:"key_metadata"`
}

func (h *WebHunter) search(ctx context.Context, query string, limit int) (searchResponse, error) {
	var payload searchRequest
	payload.Query = query
	payload.Index.ID = "web"
	payload.Limit = limit
	data, err := json.Marshal(payload)
	if err != nil {
		return searchResponse{}, fmt.Errorf("encoding context.dev search request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.baseURL+"/search", bytes.NewReader(data))
	if err != nil {
		return searchResponse{}, fmt.Errorf("building context.dev search request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+h.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "arxoial/0.2 (+https://github.com/AgentNex/Arxoial-CLI)")

	resp, err := h.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return searchResponse{}, fmt.Errorf("context.dev search: %w", ctx.Err())
		}
		return searchResponse{}, fmt.Errorf("context.dev search request failed: %s", redactSecret(err.Error(), h.apiKey))
	}
	defer func() { _ = resp.Body.Close() }()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if readErr != nil {
		return searchResponse{}, fmt.Errorf("reading context.dev search response: %w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 200 {
			snippet = snippet[:200]
		}
		if snippet != "" {
			return searchResponse{}, fmt.Errorf("context.dev search failed: http %d: %s", resp.StatusCode, snippet)
		}
		return searchResponse{}, fmt.Errorf("context.dev search failed: http %d", resp.StatusCode)
	}

	var parsed searchResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return searchResponse{}, fmt.Errorf("decoding context.dev search response: %w", err)
	}
	return parsed, nil
}

type webCandidate struct {
	lead store.Lead
}

// Hunt searches Context.dev for req.City/req.Niche in req.Arena, enforces the
// monthly credit ledger before the HTTP call, logs exact spend, and upserts
// unique leads with status HUNTED.
func (h *WebHunter) Hunt(ctx context.Context, req WebRequest) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	arena, city, niche, limit, err := normalizeHuntRequest(req.Arena, req.City, req.Niche, req.Limit, MaxWebLimit)
	if err != nil {
		return Result{}, err
	}

	now := h.now().UTC()
	monthKey := store.MonthKey(now)
	estimatedCredits := (limit + 9) / 10
	if estimatedCredits < 1 {
		estimatedCredits = 1
	}

	used, err := h.store.CreditsUsed(ctx, store.ProviderContextDev, monthKey)
	if err != nil {
		return Result{}, fmt.Errorf("checking context.dev credit budget: %w", err)
	}
	if used+estimatedCredits > h.cap {
		return Result{}, &BudgetExceededError{
			MonthKey:  monthKey,
			Used:      used,
			Cap:       h.cap,
			Requested: estimatedCredits,
		}
	}

	query := BuildWebQuery(arena, city, niche)
	response, err := h.search(ctx, query, limit)
	if err != nil {
		return Result{}, err
	}

	credits := estimatedCredits
	if response.KeyMetadata != nil && response.KeyMetadata.CreditsConsumed != nil {
		credits = *response.KeyMetadata.CreditsConsumed
	} else {
		credits = (len(response.Results) + 9) / 10
	}
	if credits < 0 {
		credits = 0
	}
	if err := h.store.AddCreditUsage(ctx, store.ProviderContextDev, ContextDevSearchEndpoint, credits, monthKey); err != nil {
		return Result{}, fmt.Errorf("recording context.dev credit usage: %w", err)
	}

	seenURLs := make(map[string]struct{}, len(response.Results))
	candidates := make([]webCandidate, 0, len(response.Results))
	deduplicated := 0
	for _, item := range response.Results {
		rawURL := strings.TrimSpace(item.URL)
		if rawURL == "" {
			continue
		}
		website := normalizeWebsite(rawURL)
		dedupeKey := normalizeDedupeURL(rawURL)
		if dedupeKey != "" {
			if _, exists := seenURLs[dedupeKey]; exists {
				deduplicated++
				continue
			}
			seenURLs[dedupeKey] = struct{}{}
		}
		if len(candidates) >= limit {
			continue
		}

		name := cleanSearchTitle(item.Title, website)
		instagram := ""
		if isInstagramURL(website) {
			instagram = normalizeInstagram(website)
		}
		flags := huntFlags{
			WebsiteMissing:  false,
			ContactPriority: instagram != "",
			HasInstagram:    instagram != "",
			SourceURL:       website,
			Snippet:         strings.TrimSpace(item.Description),
		}
		lead := store.Lead{
			Arena:        arena,
			Niche:        niche,
			Name:         name,
			City:         city,
			Website:      website,
			Instagram:    instagram,
			Source:       "web",
			PrecheckJSON: marshalFlags(flags),
			Status:       store.StatusHunted,
		}
		candidates = append(candidates, webCandidate{lead: lead})
	}

	// The SQLite uniqueness key is (name, city, phone). Disambiguate two
	// different URLs that happen to share a generic title so neither is lost.
	nameCount := make(map[string]int, len(candidates))
	leads := make([]store.Lead, 0, len(candidates))
	for _, candidate := range candidates {
		lead := candidate.lead
		baseKey := strings.ToLower(lead.Name) + "|" + strings.ToLower(lead.City)
		nameCount[baseKey]++
		if nameCount[baseKey] > 1 {
			domain := domainFromURL(lead.Website)
			suffix := domain
			if suffix == "" {
				suffix = fmt.Sprintf("#%d", nameCount[baseKey])
			}
			if nameCount[baseKey] > 2 {
				suffix = fmt.Sprintf("%s #%d", suffix, nameCount[baseKey]-1)
			}
			lead.Name = lead.Name + " (" + suffix + ")"
		}
		stored, err := h.store.UpsertLead(ctx, lead)
		if err != nil {
			return Result{}, fmt.Errorf("persisting web lead %q: %w", lead.Name, err)
		}
		leads = append(leads, stored)
	}

	remaining := h.cap - (used + credits)
	if remaining < 0 {
		remaining = 0
	}
	return Result{
		Arena:            arena,
		Source:           "web",
		City:             city,
		Niche:            niche,
		Limit:            limit,
		Count:            len(leads),
		Deduplicated:     deduplicated,
		CreditsUsed:      credits,
		CreditsRemaining: remaining,
		CreditCap:        h.cap,
		BBox:             nil,
		Leads:            leads,
	}, nil
}
