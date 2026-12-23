package auditor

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

	"github.com/arxoial/arxoial/internal/ai"
	"github.com/arxoial/arxoial/internal/store"
)

const (
	// DefaultContextDevBaseURL is the Context.dev API base URL.
	DefaultContextDevBaseURL = "https://api.context.dev/v1"
	// ContextDevScrapeEndpoint is the endpoint label recorded in credit_ledger.
	ContextDevScrapeEndpoint = "POST /v1/web/scrape"
	// DefaultMaxCredits caps one audit run's Context.dev scrape spend.
	DefaultMaxCredits = 20
	// DefaultMinScore is the leak-score threshold for a qualified lead.
	DefaultMinScore = 70
	// DefaultMonthlyCreditCap leaves headroom under the 1,000 free credits.
	DefaultMonthlyCreditCap = 950

	groqMaxTokens = 512
	maxAuditBody  = 8 << 20
)

// AuditOptions configures the Stage 2 auditor.
type AuditOptions struct {
	ContextDevAPIKey  string
	ContextDevBaseURL string
	Store             *store.Store
	Router            *ai.Router
	HTTPClient        *http.Client
	Now               func() time.Time
	MonthlyCreditCap  *int
	Precheck          PrecheckOptions
}

// AuditRequest describes one arx audit invocation.
type AuditRequest struct {
	LeadID     int64
	MaxCredits int
	MinScore   int
}

// AuditedLead is one successfully scored lead in the audit summary.
type AuditedLead struct {
	ID                  int64  `json:"id"`
	Name                string `json:"name"`
	City                string `json:"city"`
	Niche               string `json:"niche"`
	Website             string `json:"website"`
	Arena               int    `json:"arena"`
	LeakScore           int    `json:"leak_score"`
	PainPoint           string `json:"pain_point"`
	RecommendedTemplate string `json:"recommended_template"`
	RecommendedPriceINR int    `json:"recommended_price_inr"`
	WhatsAppHook        string `json:"whatsapp_hook"`
	Qualified           bool   `json:"qualified"`
	Model               string `json:"model,omitempty"`
}

// AuditSummary is the deterministic result of one audit run.
type AuditSummary struct {
	Prechecked       int           `json:"prechecked"`
	HighOpportunity  int           `json:"high_opportunity"`
	Eligible         int           `json:"eligible"`
	Audited          int           `json:"audited"`
	SkippedBudget    int           `json:"skipped_budget"`
	Qualified        int           `json:"qualified"`
	CreditsUsed      int           `json:"credits_used"`
	CreditsRemaining int           `json:"credits_remaining"`
	CreditCap        int           `json:"credit_cap"`
	MaxCredits       int           `json:"max_credits"`
	MinScore         int           `json:"min_score"`
	Leads            []AuditedLead `json:"leads"`
}

// Auditor runs Stage 1 pre-checks and spends Context.dev scrape credits only
// on active websites that need a teardown.
type Auditor struct {
	apiKey     string
	baseURL    string
	store      *store.Store
	router     *ai.Router
	client     *http.Client
	now        func() time.Time
	monthlyCap int
	precheck   PrecheckOptions
}

// NewAuditor validates options and builds an Auditor.
func NewAuditor(opts AuditOptions) (*Auditor, error) {
	apiKey := strings.TrimSpace(opts.ContextDevAPIKey)
	if apiKey == "" {
		return nil, errors.New("context.dev api key is required for audits")
	}
	if opts.Store == nil {
		return nil, errors.New("store is required for audits")
	}
	if opts.Router == nil {
		return nil, errors.New("groq router is required for audits")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(opts.ContextDevBaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultContextDevBaseURL
	}
	monthlyCap := DefaultMonthlyCreditCap
	if opts.MonthlyCreditCap != nil {
		monthlyCap = *opts.MonthlyCreditCap
	}
	if monthlyCap < 0 {
		return nil, fmt.Errorf("monthly credit cap must be non-negative, got %d", monthlyCap)
	}
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	precheckOpts := opts.Precheck
	if precheckOpts.Now == nil {
		precheckOpts.Now = now
	}
	return &Auditor{
		apiKey:     apiKey,
		baseURL:    baseURL,
		store:      opts.Store,
		router:     opts.Router,
		client:     client,
		now:        now,
		monthlyCap: monthlyCap,
		precheck:   precheckOpts,
	}, nil
}

// Run pre-checks HUNTED leads at zero credits, then scrapes and scores only
// active websites while respecting both the run's max-credits and the monthly
// credit_ledger cap.
func (a *Auditor) Run(ctx context.Context, req AuditRequest) (AuditSummary, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if req.LeadID < 0 {
		return AuditSummary{}, fmt.Errorf("lead_id must be non-negative, got %d", req.LeadID)
	}
	if req.MaxCredits < 0 {
		return AuditSummary{}, fmt.Errorf("max credits must be non-negative, got %d", req.MaxCredits)
	}
	if req.MinScore < 0 || req.MinScore > 100 {
		return AuditSummary{}, fmt.Errorf("min score must be between 0 and 100, got %d", req.MinScore)
	}

	summary := AuditSummary{
		CreditCap:  a.monthlyCap,
		MaxCredits: req.MaxCredits,
		MinScore:   req.MinScore,
		Leads:      make([]AuditedLead, 0),
	}

	if req.LeadID > 0 {
		lead, found, err := a.store.GetLead(ctx, req.LeadID)
		if err != nil {
			return AuditSummary{}, err
		}
		if !found {
			return AuditSummary{}, fmt.Errorf("lead %d not found", req.LeadID)
		}
		switch lead.Status {
		case store.StatusHunted:
			preSummary, err := RunPrecheck(ctx, a.store, a.precheck, req.LeadID)
			if err != nil {
				return AuditSummary{}, err
			}
			summary.Prechecked = preSummary.Checked
			summary.HighOpportunity = preSummary.HighOpportunity
		case store.StatusPrechecked:
			// Stage 1 already ran; proceed directly to Stage 2.
		default:
			return AuditSummary{}, fmt.Errorf("lead %d has status %s; audit requires %s or %s",
				req.LeadID, lead.Status, store.StatusHunted, store.StatusPrechecked)
		}
	} else {
		preSummary, err := RunPrecheck(ctx, a.store, a.precheck, 0)
		if err != nil {
			return AuditSummary{}, err
		}
		summary.Prechecked = preSummary.Checked
		summary.HighOpportunity = preSummary.HighOpportunity
	}

	prechecked, err := a.store.ListLeadsByStatus(ctx, store.StatusPrechecked)
	if err != nil {
		return AuditSummary{}, err
	}

	monthKey := store.MonthKey(a.now())
	spentThisRun := 0

	for _, lead := range prechecked {
		if req.LeadID > 0 && lead.ID != req.LeadID {
			continue
		}
		precheck, ok := ParsePrecheck(lead.PrecheckJSON)
		if !ok || !precheck.NeedsTeardown {
			continue
		}
		summary.Eligible++

		if spentThisRun+1 > req.MaxCredits {
			summary.SkippedBudget++
			continue
		}
		used, err := a.store.CreditsUsed(ctx, store.ProviderContextDev, monthKey)
		if err != nil {
			return AuditSummary{}, err
		}
		if used+1 > a.monthlyCap {
			summary.SkippedBudget++
			continue
		}

		credits, completion, err := a.auditLead(ctx, lead, precheck)
		if credits > 0 {
			addErr := a.store.AddCreditUsage(ctx, store.ProviderContextDev, ContextDevScrapeEndpoint, credits, monthKey)
			if addErr != nil {
				addErr = fmt.Errorf("recording context.dev scrape credits: %w", addErr)
				if err != nil {
					return AuditSummary{}, errors.Join(err, addErr)
				}
				return AuditSummary{}, addErr
			}
			spentThisRun += credits
		}
		if err != nil {
			return AuditSummary{}, err
		}

		audited, err := a.storeAuditResult(ctx, lead, completion)
		if err != nil {
			return AuditSummary{}, err
		}
		qualified := audited.LeakScore >= req.MinScore
		audited.Qualified = qualified
		if qualified {
			summary.Qualified++
		}
		summary.Audited++
		summary.Leads = append(summary.Leads, audited)
	}

	totalUsed, err := a.store.CreditsUsed(ctx, store.ProviderContextDev, monthKey)
	if err != nil {
		return AuditSummary{}, err
	}
	remaining := a.monthlyCap - totalUsed
	if remaining < 0 {
		remaining = 0
	}
	summary.CreditsUsed = spentThisRun
	summary.CreditsRemaining = remaining
	return summary, nil
}

type scrapeRequest struct {
	URL     string `json:"url"`
	Formats struct {
		Markdown bool `json:"markdown"`
	} `json:"formats"`
	SharedParams struct {
		MainContentOnly bool `json:"mainContentOnly"`
	} `json:"sharedParams"`
}

type scrapeResponse struct {
	URL      string `json:"url"`
	Markdown *struct {
		Requested bool   `json:"requested"`
		Success   *bool  `json:"success"`
		Data      string `json:"data"`
		ErrorCode string `json:"error_code"`
		Message   string `json:"message"`
	} `json:"markdown"`
	RequestID   string `json:"request_id"`
	KeyMetadata *struct {
		CreditsConsumed  *int `json:"credits_consumed"`
		CreditsRemaining *int `json:"credits_remaining"`
	} `json:"key_metadata"`
}

type auditCompletion struct {
	Arena               int    `json:"arena"`
	LeakScore           int    `json:"leak_score"`
	PainPoint           string `json:"pain_point"`
	RecommendedTemplate string `json:"recommended_template"`
	RecommendedPriceINR int    `json:"recommended_price_inr"`
	WhatsAppHook        string `json:"whatsapp_hook"`
	Model               string `json:"-"`
}

func (a *Auditor) auditLead(ctx context.Context, lead store.Lead, precheck PrecheckResult) (int, auditCompletion, error) {
	markdown, credits, err := a.scrape(ctx, lead.Website)
	if err != nil {
		return 0, auditCompletion{}, err
	}
	truncated := ai.TruncateForGroq(markdown, ai.DefaultMaxChars)

	schema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"arena": {"type": "integer", "minimum": 1, "maximum": 4},
			"leak_score": {"type": "integer", "minimum": 0, "maximum": 100},
			"pain_point": {"type": "string"},
			"recommended_template": {"type": "string", "enum": ["estimator", "direct-order", "flagship"]},
			"recommended_price_inr": {"type": "integer", "minimum": 5500, "maximum": 9500},
			"whatsapp_hook": {"type": "string"}
		},
		"required": ["arena", "leak_score", "pain_point", "recommended_template", "recommended_price_inr", "whatsapp_hook"],
		"additionalProperties": false
	}`)

	meta, _ := json.Marshal(map[string]any{
		"arena":     lead.Arena,
		"niche":     lead.Niche,
		"name":      lead.Name,
		"city":      lead.City,
		"phone":     lead.Phone,
		"instagram": lead.Instagram,
		"website":   lead.Website,
	})
	precheckJSON := lead.PrecheckJSON
	if parsed, err := json.Marshal(precheck); err == nil {
		precheckJSON = string(parsed)
	}
	userPrompt := "Lead metadata:\n" + string(meta) +
		"\n\n0-credit pre-check findings:\n" + precheckJSON +
		"\n\nPage markdown (truncated to 6000 chars):\n" + truncated

	completion, err := a.router.Complete(ctx, ai.CompletionRequest{
		MaxCompletionTokens: groqMaxTokens,
		Messages: []ai.Message{
			{
				Role:    "system",
				Content: "You are arxoial's conversion-leak auditor for Indian local businesses. Score the lead's website leak from 0 to 100 and return only the requested strict JSON object with a concrete pain point, the best demo template (estimator, direct-order, or flagship), a ₹5,500–₹9,500 price, and a short async WhatsApp hook.",
			},
			{Role: "user", Content: userPrompt},
		},
		ResponseFormat: &ai.ResponseFormat{
			Type: "json_schema",
			JSONSchema: &ai.JSONSchema{
				Name:   "arx_audit",
				Strict: true,
				Schema: schema,
			},
		},
	})
	if err != nil {
		return credits, auditCompletion{}, fmt.Errorf("scoring lead %d with groq: %w", lead.ID, err)
	}

	var score auditCompletion
	content := strings.TrimSpace(completion.Content)
	if err := json.Unmarshal([]byte(content), &score); err != nil {
		return credits, auditCompletion{}, fmt.Errorf("groq returned invalid audit JSON for lead %d: %w", lead.ID, err)
	}
	score.Model = completion.Model
	if err := validateAuditScore(score); err != nil {
		return credits, auditCompletion{}, fmt.Errorf("invalid audit score for lead %d: %w", lead.ID, err)
	}
	return credits, score, nil
}

func validateAuditScore(score auditCompletion) error {
	if score.Arena < 1 || score.Arena > 4 {
		return fmt.Errorf("arena must be between 1 and 4, got %d", score.Arena)
	}
	if score.LeakScore < 0 || score.LeakScore > 100 {
		return fmt.Errorf("leak_score must be between 0 and 100, got %d", score.LeakScore)
	}
	if strings.TrimSpace(score.PainPoint) == "" {
		return errors.New("pain_point is required")
	}
	switch strings.TrimSpace(score.RecommendedTemplate) {
	case "estimator", "direct-order", "flagship":
	default:
		return fmt.Errorf("recommended_template must be estimator, direct-order, or flagship, got %q", score.RecommendedTemplate)
	}
	if score.RecommendedPriceINR < 5500 || score.RecommendedPriceINR > 9500 {
		return fmt.Errorf("recommended_price_inr must be between 5500 and 9500, got %d", score.RecommendedPriceINR)
	}
	if strings.TrimSpace(score.WhatsAppHook) == "" {
		return errors.New("whatsapp_hook is required")
	}
	return nil
}

func (a *Auditor) storeAuditResult(ctx context.Context, lead store.Lead, score auditCompletion) (AuditedLead, error) {
	precheckJSON := MergePrecheckMap(lead.PrecheckJSON, map[string]any{
		"whatsapp_hook": strings.TrimSpace(score.WhatsAppHook),
		"audit_model":   score.Model,
	})
	if err := a.store.UpdateLeadAudit(ctx, lead.ID,
		precheckJSON,
		score.LeakScore,
		score.PainPoint,
		score.RecommendedTemplate,
		score.RecommendedPriceINR,
		store.StatusAudited,
	); err != nil {
		return AuditedLead{}, err
	}
	return AuditedLead{
		ID:                  lead.ID,
		Name:                lead.Name,
		City:                lead.City,
		Niche:               lead.Niche,
		Website:             lead.Website,
		Arena:               score.Arena,
		LeakScore:           score.LeakScore,
		PainPoint:           strings.TrimSpace(score.PainPoint),
		RecommendedTemplate: strings.TrimSpace(score.RecommendedTemplate),
		RecommendedPriceINR: score.RecommendedPriceINR,
		WhatsAppHook:        strings.TrimSpace(score.WhatsAppHook),
		Model:               score.Model,
	}, nil
}

// scrape calls Context.dev Scrape with mainContentOnly markdown and returns the
// markdown plus exact credits consumed (falling back to 1 on success).
func (a *Auditor) scrape(ctx context.Context, rawURL string) (string, int, error) {
	var payload scrapeRequest
	payload.URL = strings.TrimSpace(rawURL)
	payload.Formats.Markdown = true
	payload.SharedParams.MainContentOnly = true

	body, err := json.Marshal(payload)
	if err != nil {
		return "", 0, fmt.Errorf("encoding context.dev scrape request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/web/scrape", bytes.NewReader(body))
	if err != nil {
		return "", 0, fmt.Errorf("building context.dev scrape request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "arxoial/0.4 (+https://github.com/AgentNex/Arxoial-CLI)")

	resp, err := a.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", 0, fmt.Errorf("context.dev scrape: %w", ctx.Err())
		}
		return "", 0, fmt.Errorf("context.dev scrape request failed: %s", redactSecret(err.Error(), a.apiKey))
	}
	defer func() { _ = resp.Body.Close() }()

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxAuditBody))
	if readErr != nil {
		return "", 0, fmt.Errorf("reading context.dev scrape response: %w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(raw))
		if len(snippet) > 240 {
			snippet = snippet[:240]
		}
		snippet = redactSecret(snippet, a.apiKey)
		if snippet != "" {
			return "", 0, fmt.Errorf("context.dev scrape failed: http %d: %s", resp.StatusCode, snippet)
		}
		return "", 0, fmt.Errorf("context.dev scrape failed: http %d", resp.StatusCode)
	}

	var parsed scrapeResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", 0, fmt.Errorf("decoding context.dev scrape response: %w", err)
	}
	credits := 0
	if parsed.KeyMetadata != nil && parsed.KeyMetadata.CreditsConsumed != nil {
		credits = *parsed.KeyMetadata.CreditsConsumed
		if credits < 0 {
			credits = 0
		}
	}
	if parsed.Markdown == nil {
		return "", credits, errors.New("context.dev scrape returned no markdown output")
	}
	success := parsed.Markdown.Success == nil || *parsed.Markdown.Success
	if !success || strings.TrimSpace(parsed.Markdown.Data) == "" {
		reason := strings.TrimSpace(parsed.Markdown.Message)
		if reason == "" {
			reason = strings.TrimSpace(parsed.Markdown.ErrorCode)
		}
		if reason == "" {
			reason = "empty markdown"
		}
		return "", 0, fmt.Errorf("context.dev scrape returned no markdown: %s", redactSecret(reason, a.apiKey))
	}
	if parsed.KeyMetadata == nil || parsed.KeyMetadata.CreditsConsumed == nil {
		credits = 1
	}
	return parsed.Markdown.Data, credits, nil
}

func redactSecret(text, secret string) string {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, "[REDACTED]")
}
