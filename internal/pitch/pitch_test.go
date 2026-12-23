package pitch

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arxoial/arxoial/internal/ai"
	"github.com/arxoial/arxoial/internal/store"
)

var testNow = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

type fakeCompleter struct {
	content  string
	err      error
	requests []ai.CompletionRequest
}

func (f *fakeCompleter) Complete(_ context.Context, req ai.CompletionRequest) (ai.CompletionResult, error) {
	f.requests = append(f.requests, req)
	if f.err != nil {
		return ai.CompletionResult{}, f.err
	}
	return ai.CompletionResult{Content: f.content, Model: ai.ModelGPT}, nil
}

func newPitchStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "arx.db"))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("closing store: %v", err)
		}
	})
	return st
}

func sampleLead() store.Lead {
	return store.Lead{
		Arena:               1,
		Niche:               "tattoo",
		Name:                "Ink Active Studio",
		City:                "Goa",
		Phone:               "9876543210",
		Instagram:           "@inkactive",
		Email:               "hello@inkactive.example",
		Website:             "https://inkactive.example",
		PainPoint:           "High-ticket tattoo traffic lands in raw IG DMs with no price filter",
		RecommendedTemplate: "estimator",
		RecommendedPriceINR: 6500,
		DemoURL:             "https://demo.example.workers.dev/demo/ink-active-abc123",
		Status:              store.StatusDemoReady,
		PrecheckJSON:        `{"whatsapp_hook":"A 30-second fix for your booking flow."}`,
	}
}

func seedLead(t *testing.T, st *store.Store, lead store.Lead) store.Lead {
	t.Helper()
	seeded, err := st.UpsertLead(context.Background(), lead)
	if err != nil {
		t.Fatalf("UpsertLead() error = %v", err)
	}
	return seeded
}

func newTestGenerator(t *testing.T, st *store.Store, completer Completer, mutate func(*Options)) *Generator {
	t.Helper()
	opts := Options{
		Router:     completer,
		Store:      st,
		Now:        func() time.Time { return testNow },
		LookupPath: func(string) (string, error) { return "", exec.ErrNotFound },
	}
	if mutate != nil {
		mutate(&opts)
	}
	g, err := NewGenerator(opts)
	if err != nil {
		t.Fatalf("NewGenerator() error = %v", err)
	}
	return g
}

func TestValidChannel(t *testing.T) {
	t.Parallel()
	for _, channel := range []string{ChannelWhatsApp, ChannelInstagram, ChannelEmail} {
		if !ValidChannel(channel) {
			t.Errorf("ValidChannel(%q) = false, want true", channel)
		}
	}
	for _, channel := range []string{"", "sms", "WhatsApp", "instagram"} {
		if ValidChannel(channel) {
			t.Errorf("ValidChannel(%q) = true, want false", channel)
		}
	}
}

func TestLockAmount(t *testing.T) {
	t.Parallel()
	tests := []struct {
		price       int
		wantLock    int
		wantBalance int
	}{
		{price: 5500, wantLock: 2500, wantBalance: 3000},
		{price: 6500, wantLock: 2500, wantBalance: 4000},
		{price: 8000, wantLock: 3000, wantBalance: 5000},
		{price: 9500, wantLock: 3000, wantBalance: 6500},
	}
	for _, tt := range tests {
		lock, balance := LockAmount(tt.price)
		if lock != tt.wantLock || balance != tt.wantBalance {
			t.Errorf("LockAmount(%d) = %d/%d, want %d/%d", tt.price, lock, balance, tt.wantLock, tt.wantBalance)
		}
		if lock < MinLockINR || lock > MaxLockINR {
			t.Errorf("LockAmount(%d) lock = %d, outside %d-%d", tt.price, lock, MinLockINR, MaxLockINR)
		}
		if lock+balance != tt.price {
			t.Errorf("LockAmount(%d) sums to %d, want %d", tt.price, lock+balance, tt.price)
		}
	}
}

func TestNormalizeIndianPhone(t *testing.T) {
	t.Parallel()
	tests := []struct {
		input string
		want  string
	}{
		{input: "9876543210", want: "919876543210"},
		{input: "+91 98765 43210", want: "919876543210"},
		{input: "09876543210", want: "919876543210"},
		{input: "919876543210", want: "919876543210"},
		{input: "", want: ""},
		{input: "12", want: ""},
	}
	for _, tt := range tests {
		if got := NormalizeIndianPhone(tt.input); got != tt.want {
			t.Errorf("NormalizeIndianPhone(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestNewGeneratorValidation(t *testing.T) {
	t.Parallel()
	st := newPitchStore(t)
	tests := []struct {
		name string
		opts Options
	}{
		{name: "missing router", opts: Options{Store: st}},
		{name: "missing store", opts: Options{Router: &fakeCompleter{}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewGenerator(tt.opts); err == nil {
				t.Fatal("NewGenerator() error = nil, want validation error")
			}
		})
	}
}

func TestRunDryRunWhatsAppBuildsBriefWithoutSideEffects(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := newPitchStore(t)
	lead := seedLead(t, st, sampleLead())
	completer := &fakeCompleter{content: `{"subject":"Quick idea","message":"Hi Ink Active, I noticed your booking flow."}`}
	var commandCalls int
	g := newTestGenerator(t, st, completer, func(opts *Options) {
		opts.LookupPath = func(string) (string, error) { return "/usr/bin/termux-tool", nil }
		opts.RunCommand = func(context.Context, string, []string, string) error {
			commandCalls++
			return nil
		}
	})

	result, err := g.Run(ctx, Request{Lead: lead, Channel: ChannelWhatsApp, DryRun: true, Open: true})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.LeadID != lead.ID || result.LeadName != lead.Name || result.Channel != ChannelWhatsApp {
		t.Errorf("result identity = %+v", result)
	}
	if !result.DryRun {
		t.Error("DryRun = false, want true")
	}
	if result.Status != string(store.StatusDemoReady) {
		t.Errorf("Status = %q, want unchanged DEMO_READY", result.Status)
	}
	if result.PitchID != 0 {
		t.Errorf("PitchID = %d, want 0 on dry run", result.PitchID)
	}
	if result.ClipboardCopied || result.Opened {
		t.Errorf("clipboard/opened = %t/%t, want false on dry run", result.ClipboardCopied, result.Opened)
	}
	if commandCalls != 0 {
		t.Errorf("command calls = %d, want 0 on dry run", commandCalls)
	}
	if result.LockAmountINR != 2500 || result.BalanceINR != 4000 || result.PriceINR != 6500 {
		t.Errorf("price split = %d/%d/%d", result.PriceINR, result.LockAmountINR, result.BalanceINR)
	}
	if !strings.Contains(result.Pitch, lead.DemoURL) {
		t.Errorf("pitch missing demo URL: %q", result.Pitch)
	}
	if !strings.Contains(result.Pitch, "2500") || !strings.Contains(result.Pitch, "4000") {
		t.Errorf("pitch missing price split: %q", result.Pitch)
	}
	parsed, err := url.Parse(result.DeepLink)
	if err != nil {
		t.Fatalf("parse deep link: %v", err)
	}
	if parsed.Scheme != "https" || parsed.Host != "wa.me" || parsed.Path != "/919876543210" {
		t.Errorf("deep link = %q", result.DeepLink)
	}
	if got := parsed.Query().Get("text"); got != result.Pitch {
		t.Errorf("deep link text = %q, want pitch %q", got, result.Pitch)
	}
	if len(completer.requests) != 1 {
		t.Fatalf("AI requests = %d, want 1", len(completer.requests))
	}
	req := completer.requests[0]
	if req.ResponseFormat == nil || req.ResponseFormat.JSONSchema == nil || req.ResponseFormat.JSONSchema.Name != "arx_pitch" {
		t.Errorf("AI response format = %+v, want strict arx_pitch schema", req.ResponseFormat)
	}
	prompt := messageText(req.Messages)
	for _, want := range []string{lead.PainPoint, lead.DemoURL, "6500", "2500", "4000", "no call", "async"} {
		if !strings.Contains(strings.ToLower(prompt), strings.ToLower(want)) {
			t.Errorf("AI prompt missing %q:\n%s", want, prompt)
		}
	}

	stored, found, err := st.GetLead(ctx, lead.ID)
	if err != nil || !found {
		t.Fatalf("GetLead() = found %t, err %v", found, err)
	}
	if stored.Status != store.StatusDemoReady {
		t.Errorf("stored status = %q, want DEMO_READY after dry run", stored.Status)
	}
}

func TestRunWhatsAppCopiesAndOpensInTermux(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := newPitchStore(t)
	lead := seedLead(t, st, sampleLead())
	completer := &fakeCompleter{content: `{"subject":"Idea","message":"Hi Ink Active, quick idea for your studio."}`}
	type call struct {
		name  string
		args  []string
		stdin string
	}
	var calls []call
	g := newTestGenerator(t, st, completer, func(opts *Options) {
		opts.LookupPath = func(string) (string, error) { return "/usr/bin/termux-tool", nil }
		opts.RunCommand = func(_ context.Context, name string, args []string, stdin string) error {
			calls = append(calls, call{name: name, args: args, stdin: stdin})
			return nil
		}
	})

	result, err := g.Run(ctx, Request{Lead: lead, Channel: ChannelWhatsApp, Open: true})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !result.ClipboardCopied || !result.Opened {
		t.Errorf("clipboard/opened = %t/%t, want true/true", result.ClipboardCopied, result.Opened)
	}
	if result.PitchID <= 0 {
		t.Errorf("PitchID = %d, want positive", result.PitchID)
	}
	if result.Status != string(store.StatusPitched) {
		t.Errorf("Status = %q, want PITCHED", result.Status)
	}
	if len(calls) != 2 {
		t.Fatalf("command calls = %+v, want clipboard + open", calls)
	}
	if calls[0].name != "/usr/bin/termux-tool" || calls[0].stdin != result.Pitch {
		t.Errorf("clipboard call = %+v", calls[0])
	}
	if len(calls[1].args) != 1 || calls[1].args[0] != result.DeepLink {
		t.Errorf("open call = %+v, want deep link %q", calls[1], result.DeepLink)
	}

	stored, found, err := st.GetLead(ctx, lead.ID)
	if err != nil || !found {
		t.Fatalf("GetLead() = found %t, err %v", found, err)
	}
	if stored.Status != store.StatusPitched {
		t.Errorf("stored status = %q, want PITCHED", stored.Status)
	}
}

func TestRunJSONSkipsTermuxLaunchButLogsPitch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := newPitchStore(t)
	lead := seedLead(t, st, sampleLead())
	completer := &fakeCompleter{content: `{"subject":"Idea","message":"Hi Ink Active, quick idea."}`}
	var commandCalls int
	g := newTestGenerator(t, st, completer, func(opts *Options) {
		opts.LookupPath = func(string) (string, error) { return "/usr/bin/termux-tool", nil }
		opts.RunCommand = func(context.Context, string, []string, string) error {
			commandCalls++
			return nil
		}
	})

	result, err := g.Run(ctx, Request{Lead: lead, Channel: ChannelWhatsApp, JSON: true, Open: true})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if commandCalls != 0 {
		t.Errorf("command calls = %d, want 0 in JSON mode", commandCalls)
	}
	if result.ClipboardCopied || result.Opened {
		t.Errorf("clipboard/opened = %t/%t, want false in JSON mode", result.ClipboardCopied, result.Opened)
	}
	if result.PitchID <= 0 || result.Status != string(store.StatusPitched) {
		t.Errorf("result = %+v, want logged PITCHED pitch", result)
	}
}

func TestRunInstagramUsesProfileLink(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := newPitchStore(t)
	lead := seedLead(t, st, sampleLead())
	completer := &fakeCompleter{content: `{"subject":"Idea","message":"Hi Ink Active, quick idea."}`}
	var opened string
	g := newTestGenerator(t, st, completer, func(opts *Options) {
		opts.LookupPath = func(string) (string, error) { return "/usr/bin/termux-tool", nil }
		opts.RunCommand = func(_ context.Context, _ string, args []string, _ string) error {
			if len(args) == 1 {
				opened = args[0]
			}
			return nil
		}
	})

	result, err := g.Run(ctx, Request{Lead: lead, Channel: ChannelInstagram, Open: true})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.DeepLink != "https://instagram.com/inkactive" {
		t.Errorf("DeepLink = %q, want Instagram profile", result.DeepLink)
	}
	if opened != result.DeepLink {
		t.Errorf("opened = %q, want %q", opened, result.DeepLink)
	}
}

func TestRunEmailSendsViaBrevo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := newPitchStore(t)
	lead := seedLead(t, st, sampleLead())
	completer := &fakeCompleter{content: `{"subject":"A sharper booking flow for Ink Active","message":"Hi Ink Active, here is a quick idea."}`}

	var gotMethod, gotPath, gotKey, gotContentType string
	var gotBody struct {
		Sender struct {
			Name  string `json:"name"`
			Email string `json:"email"`
		} `json:"sender"`
		To []struct {
			Email string `json:"email"`
			Name  string `json:"name"`
		} `json:"to"`
		Subject     string `json:"subject"`
		TextContent string `json:"textContent"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotKey = r.Header.Get("api-key")
		gotContentType = r.Header.Get("Content-Type")
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("decode Brevo body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"messageId":"<20261223@smtp-relay.example>"}`)
	}))
	defer srv.Close()

	g := newTestGenerator(t, st, completer, func(opts *Options) {
		opts.BrevoBaseURL = srv.URL + "/v3"
		opts.BrevoAPIKey = "brevo_secret_value"
		opts.SenderEmail = "hello@arxoial.dev"
		opts.SenderName = "arxoial"
		opts.HTTPClient = srv.Client()
	})

	result, err := g.Run(ctx, Request{Lead: lead, Channel: ChannelEmail, JSON: true})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !result.EmailSent || result.EmailMessageID != "<20261223@smtp-relay.example>" {
		t.Errorf("email result = %+v", result)
	}
	if result.Status != string(store.StatusPitched) || result.PitchID <= 0 {
		t.Errorf("result status/pitch id = %+v", result)
	}
	if gotMethod != http.MethodPost || gotPath != "/v3/smtp/email" {
		t.Errorf("Brevo request = %s %s, want POST /v3/smtp/email", gotMethod, gotPath)
	}
	if gotKey != "brevo_secret_value" || !strings.Contains(gotContentType, "application/json") {
		t.Errorf("Brevo headers key/content-type = %q/%q", gotKey, gotContentType)
	}
	if gotBody.Sender.Email != "hello@arxoial.dev" || gotBody.Sender.Name != "arxoial" {
		t.Errorf("Brevo sender = %+v", gotBody.Sender)
	}
	if len(gotBody.To) != 1 || gotBody.To[0].Email != lead.Email {
		t.Errorf("Brevo recipients = %+v", gotBody.To)
	}
	if gotBody.Subject != result.Subject || gotBody.TextContent != result.Pitch {
		t.Errorf("Brevo subject/content = %q / %q", gotBody.Subject, gotBody.TextContent)
	}
}

func TestRunEmailDraftWithoutBrevo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := newPitchStore(t)
	lead := seedLead(t, st, sampleLead())
	completer := &fakeCompleter{content: `{"subject":"A sharper booking flow","message":"Hi Ink Active, here is a quick idea."}`}
	g := newTestGenerator(t, st, completer, nil)

	result, err := g.Run(ctx, Request{Lead: lead, Channel: ChannelEmail, JSON: true})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if result.EmailSent {
		t.Error("EmailSent = true, want false without Brevo key")
	}
	if result.Subject == "" || result.Pitch == "" {
		t.Errorf("draft = %+v, want subject and body", result)
	}
	if !strings.HasPrefix(result.DeepLink, "mailto:") {
		t.Errorf("DeepLink = %q, want mailto", result.DeepLink)
	}
	if result.PitchID <= 0 || result.Status != string(store.StatusPitched) {
		t.Errorf("draft was not logged: %+v", result)
	}
}

func TestRunEmailBrevoErrorRedactsKey(t *testing.T) {
	t.Parallel()
	st := newPitchStore(t)
	lead := seedLead(t, st, sampleLead())
	completer := &fakeCompleter{content: `{"subject":"Idea","message":"Hi Ink Active."}`}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid api key brevo_secret_value", http.StatusUnauthorized)
	}))
	defer srv.Close()
	g := newTestGenerator(t, st, completer, func(opts *Options) {
		opts.BrevoBaseURL = srv.URL + "/v3"
		opts.BrevoAPIKey = "brevo_secret_value"
		opts.SenderEmail = "hello@arxoial.dev"
		opts.HTTPClient = srv.Client()
	})

	_, err := g.Run(context.Background(), Request{Lead: lead, Channel: ChannelEmail, JSON: true})
	if err == nil {
		t.Fatal("Run() error = nil, want Brevo error")
	}
	if strings.Contains(err.Error(), "brevo_secret_value") {
		t.Errorf("error leaked Brevo key: %q", err.Error())
	}
}

func TestRunValidation(t *testing.T) {
	t.Parallel()
	st := newPitchStore(t)
	validLead := sampleLead()
	validLead.ID = 1
	tests := []struct {
		name string
		lead store.Lead
		req  Request
	}{
		{name: "zero lead id", lead: func() store.Lead { l := validLead; l.ID = 0; return l }(), req: Request{Channel: ChannelWhatsApp}},
		{name: "invalid channel", lead: validLead, req: Request{Channel: "sms"}},
		{name: "missing lead name", lead: func() store.Lead { l := validLead; l.Name = " "; return l }(), req: Request{Channel: ChannelWhatsApp}},
		{name: "missing demo url", lead: func() store.Lead { l := validLead; l.DemoURL = ""; return l }(), req: Request{Channel: ChannelWhatsApp}},
		{name: "invalid demo url", lead: func() store.Lead { l := validLead; l.DemoURL = "ftp://bad"; return l }(), req: Request{Channel: ChannelWhatsApp}},
		{name: "wrong status", lead: func() store.Lead { l := validLead; l.Status = store.StatusAudited; return l }(), req: Request{Channel: ChannelWhatsApp}},
		{name: "price below band", lead: func() store.Lead { l := validLead; l.RecommendedPriceINR = 1000; return l }(), req: Request{Channel: ChannelWhatsApp}},
		{name: "price above band", lead: func() store.Lead { l := validLead; l.RecommendedPriceINR = 12000; return l }(), req: Request{Channel: ChannelWhatsApp}},
		{name: "missing phone", lead: func() store.Lead { l := validLead; l.Phone = ""; return l }(), req: Request{Channel: ChannelWhatsApp}},
		{name: "missing instagram", lead: func() store.Lead { l := validLead; l.Instagram = ""; return l }(), req: Request{Channel: ChannelInstagram}},
		{name: "missing email", lead: func() store.Lead { l := validLead; l.Email = ""; return l }(), req: Request{Channel: ChannelEmail}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			completer := &fakeCompleter{content: `{"subject":"x","message":"y"}`}
			g := newTestGenerator(t, st, completer, nil)
			tt.req.Lead = tt.lead
			if _, err := g.Run(context.Background(), tt.req); err == nil {
				t.Fatal("Run() error = nil, want validation error")
			}
			if len(completer.requests) != 0 {
				t.Errorf("AI was called %d times before validation completed", len(completer.requests))
			}
		})
	}
}

func TestRunAIErrors(t *testing.T) {
	t.Parallel()
	st := newPitchStore(t)
	lead := seedLead(t, st, sampleLead())
	tests := []struct {
		name      string
		completer *fakeCompleter
	}{
		{name: "router failure", completer: &fakeCompleter{err: errors.New("groq down")}},
		{name: "invalid json", completer: &fakeCompleter{content: "not json"}},
		{name: "empty message", completer: &fakeCompleter{content: `{"subject":"x","message":"  "}`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newTestGenerator(t, st, tt.completer, nil)
			if _, err := g.Run(context.Background(), Request{Lead: lead, Channel: ChannelWhatsApp, DryRun: true}); err == nil {
				t.Fatal("Run() error = nil, want error")
			}
		})
	}
}

func messageText(messages []ai.Message) string {
	var b strings.Builder
	for _, message := range messages {
		switch content := message.Content.(type) {
		case string:
			b.WriteString(content)
			b.WriteString("\n")
		}
	}
	return b.String()
}
