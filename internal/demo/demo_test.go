package demo

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNewClientValidation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		opts ClientOptions
	}{
		{name: "missing worker url", opts: ClientOptions{APISecret: "secret"}},
		{name: "invalid worker url", opts: ClientOptions{WorkerURL: "://bad", APISecret: "secret"}},
		{name: "unsupported scheme", opts: ClientOptions{WorkerURL: "ftp://example.com", APISecret: "secret"}},
		{name: "missing secret", opts: ClientOptions{WorkerURL: "https://demo.example.workers.dev"}},
		{name: "blank secret", opts: ClientOptions{WorkerURL: "https://demo.example.workers.dev", APISecret: "   "}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewClient(tt.opts); err == nil {
				t.Fatal("NewClient() error = nil, want validation error")
			}
		})
	}
}

func TestValidTemplate(t *testing.T) {
	t.Parallel()
	for _, template := range []string{TemplateEstimator, TemplateDirectOrder, TemplateFlagship} {
		if !ValidTemplate(template) {
			t.Errorf("ValidTemplate(%q) = false, want true", template)
		}
	}
	for _, template := range []string{"", "neon", "Estimator"} {
		if ValidTemplate(template) {
			t.Errorf("ValidTemplate(%q) = true, want false", template)
		}
	}
}

func TestCreateDemoSendsPayloadAndParsesResponse(t *testing.T) {
	t.Parallel()

	var gotMethod, gotPath, gotAuth, gotContentType string
	var gotBody CreateRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotContentType = r.Header.Get("Content-Type")
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"url":  "https://demo.example.workers.dev/demo/ink-active-abc123",
			"slug": "ink-active-abc123",
		})
	}))
	defer srv.Close()

	client, err := NewClient(ClientOptions{
		WorkerURL:  srv.URL + "/",
		APISecret:  "demo_secret_value",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	req := CreateRequest{
		Slug:        "ink-active-abc123",
		Template:    TemplateEstimator,
		Watermarked: true,
		UPIID:       "arx@upi",
		Lead: Lead{
			ID:                  7,
			Arena:               1,
			Niche:               "tattoo",
			Name:                "Ink Active Studio",
			City:                "Goa",
			Phone:               "9876543210",
			Instagram:           "@inkactive",
			Website:             "https://inkactive.example",
			PainPoint:           "No price filter in DMs",
			RecommendedTemplate: TemplateEstimator,
			RecommendedPriceINR: 6500,
			WhatsAppHook:        "Short hook",
		},
	}
	result, err := client.CreateDemo(context.Background(), req)
	if err != nil {
		t.Fatalf("CreateDemo() error = %v", err)
	}
	if result.URL != "https://demo.example.workers.dev/demo/ink-active-abc123" || result.Slug != "ink-active-abc123" {
		t.Errorf("result = %+v", result)
	}
	if gotMethod != http.MethodPost || gotPath != "/api/demos" {
		t.Errorf("method/path = %s %s, want POST /api/demos", gotMethod, gotPath)
	}
	if gotAuth != "Bearer demo_secret_value" {
		t.Errorf("Authorization = %q, want Bearer demo_secret_value", gotAuth)
	}
	if !strings.Contains(gotContentType, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", gotContentType)
	}
	if gotBody.Template != TemplateEstimator || !gotBody.Watermarked || gotBody.UPIID != "arx@upi" {
		t.Errorf("payload top-level = %+v", gotBody)
	}
	if gotBody.Lead.Name != "Ink Active Studio" || gotBody.Lead.Phone != "9876543210" ||
		gotBody.Lead.RecommendedPriceINR != 6500 || gotBody.Lead.PainPoint != "No price filter in DMs" {
		t.Errorf("payload lead = %+v", gotBody.Lead)
	}
}

func TestCreateDemoValidation(t *testing.T) {
	t.Parallel()
	client, err := NewClient(ClientOptions{WorkerURL: "https://demo.example.workers.dev", APISecret: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		req  CreateRequest
	}{
		{name: "invalid template", req: CreateRequest{Template: "neon", Lead: Lead{Name: "Studio"}}},
		{name: "missing template", req: CreateRequest{Lead: Lead{Name: "Studio"}}},
		{name: "missing lead name", req: CreateRequest{Template: TemplateEstimator}},
		{name: "blank lead name", req: CreateRequest{Template: TemplateEstimator, Lead: Lead{Name: "  "}}},
		{
			name: "price outside band",
			req: CreateRequest{
				Template: TemplateEstimator,
				Lead:     Lead{Name: "Studio", RecommendedPriceINR: 1200},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := client.CreateDemo(context.Background(), tc.req); err == nil {
				t.Fatal("CreateDemo() error = nil, want validation error")
			}
		})
	}
}

func TestCreateDemoHTTPAndResponseErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{
			name:    "unauthorized",
			status:  http.StatusUnauthorized,
			body:    `{"error":"unauthorized"}`,
			wantErr: "401",
		},
		{
			name:    "worker error text",
			status:  http.StatusBadRequest,
			body:    `{"error":"invalid_payload"}`,
			wantErr: "invalid_payload",
		},
		{
			name:    "invalid json response",
			status:  http.StatusOK,
			body:    `not json`,
			wantErr: "invalid",
		},
		{
			name:    "missing url and slug",
			status:  http.StatusOK,
			body:    `{}`,
			wantErr: "missing",
		},
		{
			name:    "relative url rejected",
			status:  http.StatusOK,
			body:    `{"url":"/demo/x","slug":"x"}`,
			wantErr: "url",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer srv.Close()

			client, err := NewClient(ClientOptions{WorkerURL: srv.URL, APISecret: "super_secret_value", HTTPClient: srv.Client()})
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.CreateDemo(context.Background(), CreateRequest{
				Template: TemplateFlagship,
				Lead:     Lead{Name: "Studio"},
			})
			if err == nil {
				t.Fatal("CreateDemo() error = nil, want error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want substring %q", err.Error(), tt.wantErr)
			}
			if strings.Contains(err.Error(), "super_secret_value") {
				t.Errorf("error leaked API secret: %q", err.Error())
			}
		})
	}
}

func TestCreateDemoRedactsSecretFromErrorBody(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "rejected token super_secret_value", http.StatusForbidden)
	}))
	defer srv.Close()

	client, err := NewClient(ClientOptions{WorkerURL: srv.URL, APISecret: "super_secret_value", HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.CreateDemo(context.Background(), CreateRequest{Template: TemplateEstimator, Lead: Lead{Name: "Studio"}})
	if err == nil {
		t.Fatal("CreateDemo() error = nil, want error")
	}
	if strings.Contains(err.Error(), "super_secret_value") {
		t.Errorf("error leaked API secret: %q", err.Error())
	}
}
