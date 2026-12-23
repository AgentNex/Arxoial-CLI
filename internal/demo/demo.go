// Package demo creates instant preview demos on the Cloudflare Worker in
// edge/demo-worker and returns their public preview URLs.
package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	// TemplateEstimator is the interactive 3-step quote estimator template.
	TemplateEstimator = "estimator"
	// TemplateDirectOrder is the commission-free catalog + cart template.
	TemplateDirectOrder = "direct-order"
	// TemplateFlagship is the editorial portfolio + trust vault template.
	TemplateFlagship = "flagship"

	// PreviewTTLDays is the KV TTL applied by the Worker to unpaid previews.
	PreviewTTLDays = 14

	defaultTimeout  = 15 * time.Second
	maxResponseBody = 1 << 20
)

var slugRE = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,46}[a-z0-9])?$`)

// ValidTemplate reports whether template is one of the supported demo
// templates.
func ValidTemplate(template string) bool {
	switch template {
	case TemplateEstimator, TemplateDirectOrder, TemplateFlagship:
		return true
	default:
		return false
	}
}

// Lead is the lead metadata sent to the demo Worker.
type Lead struct {
	ID                  int64  `json:"id,omitempty"`
	Arena               int    `json:"arena,omitempty"`
	Niche               string `json:"niche,omitempty"`
	Name                string `json:"name"`
	City                string `json:"city,omitempty"`
	Phone               string `json:"phone,omitempty"`
	Instagram           string `json:"instagram,omitempty"`
	Website             string `json:"website,omitempty"`
	PainPoint           string `json:"pain_point,omitempty"`
	RecommendedTemplate string `json:"recommended_template,omitempty"`
	RecommendedPriceINR int    `json:"recommended_price_inr,omitempty"`
	WhatsAppHook        string `json:"whatsapp_hook,omitempty"`
}

// CreateRequest is the JSON payload accepted by POST /api/demos.
type CreateRequest struct {
	Slug        string `json:"slug,omitempty"`
	Template    string `json:"template"`
	Watermarked bool   `json:"watermarked"`
	UPIID       string `json:"upi_id,omitempty"`
	Lead        Lead   `json:"lead"`
}

// CreateResult is the response returned by the demo Worker.
type CreateResult struct {
	URL  string `json:"url"`
	Slug string `json:"slug"`
}

// ClientOptions configures a demo Worker client.
type ClientOptions struct {
	WorkerURL  string
	APISecret  string
	HTTPClient *http.Client
}

// Client talks to the Cloudflare demo Worker.
type Client struct {
	baseURL    string
	apiSecret  string
	httpClient *http.Client
}

// NewClient validates options and builds a Client.
func NewClient(opts ClientOptions) (*Client, error) {
	rawURL := strings.TrimSpace(opts.WorkerURL)
	if rawURL == "" {
		return nil, errors.New("demo worker URL is required (set ARX_DEMO_WORKER_URL)")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fmt.Errorf("invalid demo worker URL %q: must be an http(s) URL", rawURL)
	}
	secret := strings.TrimSpace(opts.APISecret)
	if secret == "" {
		return nil, errors.New("demo API secret is required (set ARX_DEMO_API_SECRET)")
	}
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: defaultTimeout}
	}
	return &Client{
		baseURL:    strings.TrimRight(rawURL, "/"),
		apiSecret:  secret,
		httpClient: client,
	}, nil
}

// CreateDemo sends a validated demo payload to the Worker and returns its URL
// and slug.
func (c *Client) CreateDemo(ctx context.Context, req CreateRequest) (CreateResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if c == nil {
		return CreateResult{}, errors.New("demo client is nil")
	}
	req = normalizeRequest(req)
	if err := validateRequest(req); err != nil {
		return CreateResult{}, err
	}

	body, err := json.Marshal(req)
	if err != nil {
		return CreateResult{}, fmt.Errorf("encoding demo request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/demos", bytes.NewReader(body))
	if err != nil {
		return CreateResult{}, fmt.Errorf("building demo request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.apiSecret)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("User-Agent", "arxoial/0.5 (+https://github.com/AgentNex/Arxoial-CLI)")

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return CreateResult{}, fmt.Errorf("demo worker request: %w", ctx.Err())
		}
		return CreateResult{}, fmt.Errorf("demo worker request failed: %s", redactSecret(err.Error(), c.apiSecret))
	}
	defer func() { _ = resp.Body.Close() }()

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if readErr != nil {
		return CreateResult{}, fmt.Errorf("reading demo worker response: %w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message := errorMessage(raw)
		message = truncate(redactSecret(message, c.apiSecret), 240)
		if message != "" {
			return CreateResult{}, fmt.Errorf("demo worker request failed: http %d: %s", resp.StatusCode, message)
		}
		return CreateResult{}, fmt.Errorf("demo worker request failed: http %d", resp.StatusCode)
	}

	var result CreateResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return CreateResult{}, fmt.Errorf("demo worker returned invalid JSON: %w", err)
	}
	result.URL = strings.TrimSpace(result.URL)
	result.Slug = strings.TrimSpace(result.Slug)
	if result.URL == "" || result.Slug == "" {
		return CreateResult{}, errors.New("demo worker response missing url or slug")
	}
	parsed, err := url.Parse(result.URL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return CreateResult{}, fmt.Errorf("demo worker returned invalid url %q", result.URL)
	}
	return result, nil
}

func normalizeRequest(req CreateRequest) CreateRequest {
	req.Slug = strings.ToLower(strings.TrimSpace(req.Slug))
	req.Template = strings.ToLower(strings.TrimSpace(req.Template))
	req.UPIID = strings.TrimSpace(req.UPIID)
	req.Lead.Niche = strings.TrimSpace(req.Lead.Niche)
	req.Lead.Name = strings.TrimSpace(req.Lead.Name)
	req.Lead.City = strings.TrimSpace(req.Lead.City)
	req.Lead.Phone = strings.TrimSpace(req.Lead.Phone)
	req.Lead.Instagram = strings.TrimSpace(req.Lead.Instagram)
	req.Lead.Website = strings.TrimSpace(req.Lead.Website)
	req.Lead.PainPoint = strings.TrimSpace(req.Lead.PainPoint)
	req.Lead.RecommendedTemplate = strings.ToLower(strings.TrimSpace(req.Lead.RecommendedTemplate))
	req.Lead.WhatsAppHook = strings.TrimSpace(req.Lead.WhatsAppHook)
	return req
}

func validateRequest(req CreateRequest) error {
	if !ValidTemplate(req.Template) {
		return fmt.Errorf("template must be estimator, direct-order, or flagship, got %q", req.Template)
	}
	if req.Lead.Name == "" {
		return errors.New("lead.name is required")
	}
	if req.Slug != "" && !slugRE.MatchString(req.Slug) {
		return fmt.Errorf("slug %q must use lowercase letters, digits, and hyphens", req.Slug)
	}
	if req.Lead.Arena < 0 || req.Lead.Arena > 4 {
		return fmt.Errorf("lead.arena must be between 1 and 4, got %d", req.Lead.Arena)
	}
	if req.Lead.RecommendedPriceINR < 0 ||
		(req.Lead.RecommendedPriceINR != 0 && (req.Lead.RecommendedPriceINR < 5500 || req.Lead.RecommendedPriceINR > 9500)) {
		return fmt.Errorf("lead.recommended_price_inr must be 0 or between 5500 and 9500, got %d", req.Lead.RecommendedPriceINR)
	}
	return nil
}

func errorMessage(raw []byte) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return ""
	}
	var parsed struct {
		Error   string `json:"error"`
		Detail  string `json:"detail"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
		for _, value := range []string{parsed.Error, parsed.Detail, parsed.Message} {
			if strings.TrimSpace(value) != "" {
				return strings.TrimSpace(value)
			}
		}
	}
	return trimmed
}

func truncate(value string, max int) string {
	if max <= 0 || len(value) <= max {
		return value
	}
	return value[:max]
}

func redactSecret(text, secret string) string {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, "[REDACTED]")
}
