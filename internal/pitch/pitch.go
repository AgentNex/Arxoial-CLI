// Package pitch writes and delivers zero-call UPI pitches for audited leads.
package pitch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/mail"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/arxoial/arxoial/internal/ai"
	"github.com/arxoial/arxoial/internal/store"
)

const (
	// ChannelWhatsApp sends a wa.me deep link.
	ChannelWhatsApp = "whatsapp"
	// ChannelInstagram copies the pitch and links to the Instagram profile.
	ChannelInstagram = "ig"
	// ChannelEmail drafts or sends an email through Brevo.
	ChannelEmail = "email"

	// MinPriceINR and MaxPriceINR are the allowed project price band.
	MinPriceINR = 5500
	MaxPriceINR = 9500
	// MinLockINR and MaxLockINR are the allowed UPI lock amount.
	MinLockINR = 2500
	MaxLockINR = 3000
	// DefaultPriceINR is used when a lead has no recommended price yet.
	DefaultPriceINR = 6500

	// DefaultBrevoBaseURL is the Brevo API root.
	DefaultBrevoBaseURL = "https://api.brevo.com/v3"
	// DefaultBrevoSenderName is used when no sender name is configured.
	DefaultBrevoSenderName = "arxoial"

	defaultHTTPTimeout = 15 * time.Second
	maxResponseBody    = 512 * 1024
)

// Completer is the subset of *ai.Router used by the pitch generator.
type Completer interface {
	Complete(context.Context, ai.CompletionRequest) (ai.CompletionResult, error)
}

// Options configures a Generator.
type Options struct {
	Router     Completer
	Store      *store.Store
	Now        func() time.Time
	LookupPath func(string) (string, error)
	RunCommand func(ctx context.Context, name string, args []string, stdin string) error
	HTTPClient *http.Client

	BrevoBaseURL string
	BrevoAPIKey  string
	SenderEmail  string
	SenderName   string
}

// Generator produces and records pitches.
type Generator struct {
	router      Completer
	store       *store.Store
	now         func() time.Time
	lookupPath  func(string) (string, error)
	runCommand  func(context.Context, string, []string, string) error
	httpClient  *http.Client
	brevoURL    string
	brevoAPIKey string
	senderEmail string
	senderName  string
}

// Request describes one pitch invocation.
type Request struct {
	Lead    store.Lead
	Channel string
	DryRun  bool
	JSON    bool
	Open    bool
}

// Result is the deterministic outcome of a pitch invocation.
type Result struct {
	LeadID          int64  `json:"lead_id"`
	LeadName        string `json:"lead_name"`
	Channel         string `json:"channel"`
	Subject         string `json:"subject"`
	Pitch           string `json:"pitch"`
	DeepLink        string `json:"deep_link"`
	PriceINR        int    `json:"price_inr"`
	LockAmountINR   int    `json:"lock_amount_inr"`
	BalanceINR      int    `json:"balance_inr"`
	Status          string `json:"status"`
	DryRun          bool   `json:"dry_run"`
	PitchID         int64  `json:"pitch_id,omitempty"`
	ClipboardCopied bool   `json:"clipboard_copied"`
	Opened          bool   `json:"opened"`
	EmailSent       bool   `json:"email_sent"`
	EmailMessageID  string `json:"email_message_id,omitempty"`
}

// Draft is the generated message before delivery.
type Draft struct {
	Subject string
	Message string
}

// ValidChannel reports whether channel is supported.
func ValidChannel(channel string) bool {
	switch channel {
	case ChannelWhatsApp, ChannelInstagram, ChannelEmail:
		return true
	default:
		return false
	}
}

// LockAmount splits price into the UPI lock amount (₹2,500–₹3,000) and the
// balance due on live handover.
func LockAmount(price int) (lock, balance int) {
	if price <= 0 {
		return 0, 0
	}
	raw := int(math.Round(float64(price)*0.4/500.0)) * 500
	lock = raw
	if lock < MinLockINR {
		lock = MinLockINR
	}
	if lock > MaxLockINR {
		lock = MaxLockINR
	}
	return lock, price - lock
}

// NormalizeIndianPhone returns a wa.me-ready Indian number (91XXXXXXXXXX), or
// an empty string when the input cannot be normalized.
func NormalizeIndianPhone(phone string) string {
	var digits strings.Builder
	for _, r := range phone {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		}
	}
	value := digits.String()
	value = strings.TrimLeft(value, "0")
	switch {
	case len(value) == 10:
		return "91" + value
	case len(value) == 12 && strings.HasPrefix(value, "91"):
		return value
	default:
		return ""
	}
}

// NewGenerator validates options and builds a Generator.
func NewGenerator(opts Options) (*Generator, error) {
	if opts.Router == nil {
		return nil, errors.New("pitch router is required")
	}
	if opts.Store == nil {
		return nil, errors.New("pitch store is required")
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	lookupPath := opts.LookupPath
	if lookupPath == nil {
		lookupPath = exec.LookPath
	}
	runCommand := opts.RunCommand
	if runCommand == nil {
		runCommand = defaultRunCommand
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	brevoURL := strings.TrimRight(strings.TrimSpace(opts.BrevoBaseURL), "/")
	if brevoURL == "" {
		brevoURL = DefaultBrevoBaseURL
	}
	senderName := strings.TrimSpace(opts.SenderName)
	if senderName == "" {
		senderName = DefaultBrevoSenderName
	}
	return &Generator{
		router:      opts.Router,
		store:       opts.Store,
		now:         now,
		lookupPath:  lookupPath,
		runCommand:  runCommand,
		httpClient:  httpClient,
		brevoURL:    brevoURL,
		brevoAPIKey: strings.TrimSpace(opts.BrevoAPIKey),
		senderEmail: strings.TrimSpace(opts.SenderEmail),
		senderName:  senderName,
	}, nil
}

// Run generates a pitch and, unless this is a dry run, delivers what it can,
// logs it, and marks the lead PITCHED.
func (g *Generator) Run(ctx context.Context, req Request) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if g == nil {
		return Result{}, errors.New("pitch generator is nil")
	}
	lead := req.Lead
	channel := strings.ToLower(strings.TrimSpace(req.Channel))
	if !ValidChannel(channel) {
		return Result{}, fmt.Errorf("channel must be whatsapp, ig, or email, got %q", req.Channel)
	}
	price, err := validateLead(lead, channel)
	if err != nil {
		return Result{}, err
	}
	lock, balance := LockAmount(price)

	draft, err := g.draft(ctx, lead, channel, price, lock, balance)
	if err != nil {
		return Result{}, err
	}
	deepLink, err := deepLinkFor(lead, channel, draft)
	if err != nil {
		return Result{}, err
	}

	result := Result{
		LeadID:        lead.ID,
		LeadName:      lead.Name,
		Channel:       channel,
		Subject:       draft.Subject,
		Pitch:         draft.Message,
		DeepLink:      deepLink,
		PriceINR:      price,
		LockAmountINR: lock,
		BalanceINR:    balance,
		Status:        string(lead.Status),
		DryRun:        req.DryRun,
	}
	if req.DryRun {
		return result, nil
	}

	switch channel {
	case ChannelWhatsApp, ChannelInstagram:
		if !req.JSON {
			copied, err := g.copyToClipboard(ctx, draft.Message)
			if err != nil {
				return Result{}, err
			}
			result.ClipboardCopied = copied
			if req.Open {
				opened, err := g.openURL(ctx, deepLink)
				if err != nil {
					return Result{}, err
				}
				result.Opened = opened
			}
		}
	case ChannelEmail:
		if g.brevoAPIKey != "" {
			messageID, err := g.sendBrevo(ctx, lead, draft)
			if err != nil {
				return Result{}, err
			}
			result.EmailSent = true
			result.EmailMessageID = messageID
		}
	}

	pitchID, err := g.store.AddPitch(ctx, store.Pitch{
		LeadID:     lead.ID,
		Channel:    channel,
		ScriptText: draft.Message,
		DeepLink:   deepLink,
	})
	if err != nil {
		return Result{}, err
	}
	if err := g.store.UpdateLeadStatus(ctx, lead.ID, store.StatusPitched); err != nil {
		return Result{}, err
	}
	result.PitchID = pitchID
	result.Status = string(store.StatusPitched)
	return result, nil
}

func validateLead(lead store.Lead, channel string) (int, error) {
	if lead.ID <= 0 {
		return 0, fmt.Errorf("lead id must be positive, got %d", lead.ID)
	}
	if strings.TrimSpace(lead.Name) == "" {
		return 0, errors.New("lead name is required")
	}
	if !isHTTPURL(lead.DemoURL) {
		return 0, fmt.Errorf("lead %d has no valid demo_url; run `arx demo create` first", lead.ID)
	}
	if lead.Status != store.StatusDemoReady && lead.Status != store.StatusPitched {
		return 0, fmt.Errorf("lead %d has status %s; pitch requires %s (run `arx demo create` first)", lead.ID, lead.Status, store.StatusDemoReady)
	}
	price := lead.RecommendedPriceINR
	if price == 0 {
		price = DefaultPriceINR
	}
	if price < MinPriceINR || price > MaxPriceINR {
		return 0, fmt.Errorf("lead recommended price must be between %d and %d INR, got %d", MinPriceINR, MaxPriceINR, price)
	}
	switch channel {
	case ChannelWhatsApp:
		if NormalizeIndianPhone(lead.Phone) == "" {
			return 0, fmt.Errorf("lead %d has no usable Indian phone number for WhatsApp", lead.ID)
		}
	case ChannelInstagram:
		if strings.TrimSpace(lead.Instagram) == "" {
			return 0, fmt.Errorf("lead %d has no Instagram handle", lead.ID)
		}
	case ChannelEmail:
		email := strings.TrimSpace(lead.Email)
		if _, err := mail.ParseAddress(email); err != nil {
			return 0, fmt.Errorf("lead %d has no valid email address", lead.ID)
		}
	}
	return price, nil
}

func isHTTPURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && parsed.Host != "" && (parsed.Scheme == "http" || parsed.Scheme == "https")
}

func (g *Generator) draft(ctx context.Context, lead store.Lead, channel string, price, lock, balance int) (Draft, error) {
	hook := precheckString(lead.PrecheckJSON, "whatsapp_hook")
	prompt := fmt.Sprintf(`Write one concise, zero-fluff outreach message for an Indian small business.

RULES
- Async text only: no call, no phone call, no meeting, no voice note. Say plainly that everything is handled over text.
- Use the live preview link exactly: %s
- Total project price: %d INR. Split it exactly: %d INR to lock the slot via UPI, then %d INR balance on live handover.
- Mention the specific pain point, not generic praise.
- WhatsApp/Instagram: under 700 characters, 2-4 short sentences. Email: under 1400 characters.
- No markdown headings, no emojis, no fake urgency, no guarantees.
- Sign off as the studio behind the preview, not as a marketplace.

LEAD
name: %s
niche: %s
city: %s
website: %s
pain_point: %s
whatsapp_hook: %s
demo_url: %s
channel: %s

Return JSON with "subject" (short email subject) and "message" (the pitch text).`,
		lead.DemoURL, price, lock, balance,
		lead.Name, lead.Niche, lead.City, lead.Website, lead.PainPoint, hook, lead.DemoURL, channel,
	)
	schema := json.RawMessage(`{"type":"object","properties":{"subject":{"type":"string"},"message":{"type":"string"}},"required":["subject","message"],"additionalProperties":false}`)
	temperature := 0.4
	result, err := g.router.Complete(ctx, ai.CompletionRequest{
		Messages: []ai.Message{
			{Role: "system", Content: "You write short, honest, async outreach for small businesses. Return JSON only."},
			{Role: "user", Content: prompt},
		},
		MaxCompletionTokens: 700,
		Temperature:         &temperature,
		ResponseFormat: &ai.ResponseFormat{
			Type: "json_schema",
			JSONSchema: &ai.JSONSchema{
				Name:   "arx_pitch",
				Strict: true,
				Schema: schema,
			},
		},
	})
	if err != nil {
		return Draft{}, fmt.Errorf("generating pitch: %w", err)
	}

	var reply struct {
		Subject string `json:"subject"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(result.Content), &reply); err != nil {
		return Draft{}, fmt.Errorf("pitch model returned invalid JSON: %w", err)
	}
	message := strings.TrimSpace(reply.Message)
	if message == "" {
		return Draft{}, errors.New("pitch model returned an empty message")
	}
	subject := strings.TrimSpace(reply.Subject)
	if subject == "" {
		subject = "Quick idea for " + strings.TrimSpace(lead.Name)
	}
	message = ensureFacts(message, lead.DemoURL, lock, balance)
	if len([]rune(message)) > 4000 {
		message = string([]rune(message)[:4000])
	}
	return Draft{Subject: subject, Message: message}, nil
}

func ensureFacts(message, demoURL string, lock, balance int) string {
	normalized := strings.ReplaceAll(message, ",", "")
	if !strings.Contains(normalized, demoURL) {
		message += "\n\nPreview: " + demoURL
	}
	if !strings.Contains(normalized, strconv.Itoa(lock)) || !strings.Contains(normalized, strconv.Itoa(balance)) {
		message += fmt.Sprintf("\n\nTo start: ₹%d to lock, ₹%d balance on live handover (total ₹%d).", lock, balance, lock+balance)
	}
	return strings.TrimSpace(message)
}

func precheckString(raw, key string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || key == "" {
		return ""
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return ""
	}
	value, ok := fields[key].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(value)
}

func deepLinkFor(lead store.Lead, channel string, draft Draft) (string, error) {
	switch channel {
	case ChannelWhatsApp:
		phone := NormalizeIndianPhone(lead.Phone)
		if phone == "" {
			return "", errors.New("cannot build WhatsApp link without a usable phone number")
		}
		return "https://wa.me/" + phone + "?text=" + url.QueryEscape(draft.Message), nil
	case ChannelInstagram:
		handle := strings.TrimSpace(lead.Instagram)
		if strings.HasPrefix(handle, "http://") || strings.HasPrefix(handle, "https://") {
			if !isHTTPURL(handle) {
				return "", fmt.Errorf("invalid Instagram URL %q", handle)
			}
			return handle, nil
		}
		handle = strings.TrimPrefix(handle, "@")
		if handle == "" {
			return "", errors.New("cannot build Instagram link without a handle")
		}
		return "https://instagram.com/" + url.PathEscape(handle), nil
	case ChannelEmail:
		email := strings.TrimSpace(lead.Email)
		if _, err := mail.ParseAddress(email); err != nil {
			return "", fmt.Errorf("invalid email address %q", email)
		}
		query := url.Values{}
		query.Set("subject", draft.Subject)
		query.Set("body", draft.Message)
		return "mailto:" + email + "?" + query.Encode(), nil
	default:
		return "", fmt.Errorf("unsupported channel %q", channel)
	}
}

func (g *Generator) copyToClipboard(ctx context.Context, text string) (bool, error) {
	path, err := g.lookupPath("termux-clipboard-set")
	if err != nil {
		return false, nil
	}
	if err := g.runCommand(ctx, path, nil, text); err != nil {
		return false, fmt.Errorf("copying pitch to clipboard: %w", err)
	}
	return true, nil
}

func (g *Generator) openURL(ctx context.Context, target string) (bool, error) {
	path, err := g.lookupPath("termux-open-url")
	if err != nil {
		return false, nil
	}
	if err := g.runCommand(ctx, path, []string{target}, ""); err != nil {
		return false, fmt.Errorf("opening %s: %w", target, err)
	}
	return true, nil
}

func defaultRunCommand(ctx context.Context, name string, args []string, stdin string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return fmt.Errorf("%s: %w (%s)", name, err, detail)
		}
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func (g *Generator) sendBrevo(ctx context.Context, lead store.Lead, draft Draft) (string, error) {
	if g.senderEmail == "" {
		return "", errors.New("sender email is required to send via Brevo (set ARX_EMAIL_FROM or brevo.sender_email)")
	}
	payload := map[string]any{
		"sender": map[string]string{
			"name":  g.senderName,
			"email": g.senderEmail,
		},
		"to": []map[string]string{{
			"email": strings.TrimSpace(lead.Email),
			"name":  strings.TrimSpace(lead.Name),
		}},
		"subject":     draft.Subject,
		"textContent": draft.Message,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("encoding Brevo email: %w", err)
	}
	endpoint := g.brevoURL + "/smtp/email"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return "", fmt.Errorf("building Brevo request: %w", err)
	}
	req.Header.Set("api-key", g.brevoAPIKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("sending Brevo email: %s", redactSecret(err.Error(), g.brevoAPIKey))
	}
	defer func() { _ = resp.Body.Close() }()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if readErr != nil {
		return "", fmt.Errorf("reading Brevo response: %w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail := truncate(redactSecret(strings.TrimSpace(string(body)), g.brevoAPIKey), 240)
		if detail != "" {
			return "", fmt.Errorf("Brevo email failed: http %d: %s", resp.StatusCode, detail)
		}
		return "", fmt.Errorf("Brevo email failed: http %d", resp.StatusCode)
	}
	var reply struct {
		MessageID string `json:"messageId"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return "", fmt.Errorf("Brevo returned invalid JSON: %w", err)
	}
	return strings.TrimSpace(reply.MessageID), nil
}

func redactSecret(text, secret string) string {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, "[REDACTED]")
}

func truncate(value string, max int) string {
	if max <= 0 || len(value) <= max {
		return value
	}
	return value[:max]
}
