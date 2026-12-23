package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/arxoial/arxoial/internal/store"
)

func pitchReadyLeadFixture(name string) store.Lead {
	lead := auditedLeadFixture(name)
	lead.Status = store.StatusDemoReady
	lead.DemoURL = "https://demo.example.workers.dev/demo/ink-active-abc123"
	lead.Email = "hello@inkactive.example"
	return lead
}

func mockGroqPitch(t *testing.T, subject, message string) *httptest.Server {
	t.Helper()
	content, err := json.Marshal(map[string]string{"subject": subject, "message": message})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("path = %q, want /chat/completions", r.URL.Path)
		}
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		writePingResponse(w, body.Model, string(content))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestPitchDryRunJSON(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	st := setupLeadCLI(t, tc)
	lead, err := st.UpsertLead(context.Background(), pitchReadyLeadFixture("Ink Active"))
	if err != nil {
		t.Fatal(err)
	}
	srv := mockGroqPitch(t, "A sharper booking flow", "Hi Ink Active, quick idea for your booking flow.")
	tc.app.GroqBaseURL = srv.URL

	stdout, stderr, err := tc.run(t, "pitch", "--lead-id", "1", "--channel", "whatsapp", "--dry-run", "--json")
	if err != nil {
		t.Fatalf("pitch --dry-run --json error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	var result pitchResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	if result.LeadID != lead.ID || result.LeadName != "Ink Active" || result.Channel != "whatsapp" {
		t.Errorf("result = %+v", result)
	}
	if !result.DryRun || result.Status != string(store.StatusDemoReady) || result.PitchID != 0 {
		t.Errorf("dry-run fields = %+v", result)
	}
	if result.LockAmountINR != 2500 || result.BalanceINR != 4000 {
		t.Errorf("price split = %d/%d", result.LockAmountINR, result.BalanceINR)
	}
	if !strings.HasPrefix(result.DeepLink, "https://wa.me/919876543210?text=") {
		t.Errorf("DeepLink = %q", result.DeepLink)
	}
	if !strings.Contains(result.Pitch, lead.DemoURL) {
		t.Errorf("Pitch missing demo URL: %q", result.Pitch)
	}

	stored, found, err := st.GetLead(context.Background(), lead.ID)
	if err != nil || !found {
		t.Fatalf("GetLead = found %t err %v", found, err)
	}
	if stored.Status != store.StatusDemoReady {
		t.Errorf("stored status = %q, want DEMO_READY after dry run", stored.Status)
	}
}

func TestPitchJSONLogsAndMarksPitched(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	st := setupLeadCLI(t, tc)
	lead, err := st.UpsertLead(context.Background(), pitchReadyLeadFixture("Ink Active"))
	if err != nil {
		t.Fatal(err)
	}
	srv := mockGroqPitch(t, "A sharper booking flow", "Hi Ink Active, quick idea.")
	tc.app.GroqBaseURL = srv.URL

	stdout, stderr, err := tc.run(t, "pitch", "--lead-id", "1", "--channel", "whatsapp", "--json")
	if err != nil {
		t.Fatalf("pitch --json error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	var result pitchResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	if result.DryRun {
		t.Error("DryRun = true, want false")
	}
	if result.Status != string(store.StatusPitched) || result.PitchID <= 0 {
		t.Errorf("result = %+v, want logged PITCHED pitch", result)
	}
	if result.ClipboardCopied || result.Opened {
		t.Errorf("clipboard/opened = %t/%t, want false in JSON mode", result.ClipboardCopied, result.Opened)
	}

	stored, found, err := st.GetLead(context.Background(), lead.ID)
	if err != nil || !found {
		t.Fatalf("GetLead = found %t err %v", found, err)
	}
	if stored.Status != store.StatusPitched {
		t.Errorf("stored status = %q, want PITCHED", stored.Status)
	}
}

func TestPitchHumanOutputAndEmailDraft(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	st := setupLeadCLI(t, tc)
	if _, err := st.UpsertLead(context.Background(), pitchReadyLeadFixture("Ink Active")); err != nil {
		t.Fatal(err)
	}
	srv := mockGroqPitch(t, "A sharper booking flow", "Hi Ink Active, quick idea.")
	tc.app.GroqBaseURL = srv.URL

	stdout, stderr, err := tc.run(t, "pitch", "--lead-id", "1", "--channel", "email", "--dry-run")
	if err != nil {
		t.Fatalf("pitch email --dry-run error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	for _, want := range []string{
		"arx pitch",
		"lead: Ink Active (id=1)",
		"channel: email",
		"subject: A sharper booking flow",
		"lock: 2500",
		"balance: 4000",
		"email_sent: false",
		"status: DEMO_READY",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}
}

func TestPitchValidationAndErrors(t *testing.T) {
	t.Parallel()

	t.Run("flag validation", func(t *testing.T) {
		tc := newTestCLI(t)
		setupLeadCLI(t, tc)
		for _, args := range [][]string{
			{"pitch"},
			{"pitch", "--lead-id", "0", "--channel", "whatsapp"},
			{"pitch", "--lead-id", "-1", "--channel", "whatsapp"},
			{"pitch", "--lead-id", "1", "--channel", "sms"},
			{"pitch", "--lead-id", "1"},
		} {
			stdout, _, err := tc.run(t, append(args, "--json")...)
			if err == nil {
				t.Errorf("%v error = nil, want validation error", args)
			}
			if stdout != "" {
				t.Errorf("%v stdout = %q, want empty on error", args, stdout)
			}
		}
	})

	t.Run("missing groq key", func(t *testing.T) {
		tc := newTestCLI(t)
		tc.writeDotEnv(t, "CONTEXT_DEV_API_KEY=ctx_test\nMAPTILER_API_KEY=map_test\nARX_DEMO_WORKER_URL=https://demo.example.workers.dev\nARX_DEMO_API_SECRET=demo_secret\n")
		if _, _, err := tc.run(t, "init", "--json"); err != nil {
			t.Fatal(err)
		}
		stdout, _, err := tc.run(t, "pitch", "--lead-id", "1", "--channel", "whatsapp", "--json")
		if err == nil || !strings.Contains(err.Error(), "GROQ_API_KEY") {
			t.Fatalf("error = %v, want GROQ_API_KEY", err)
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want empty", stdout)
		}
	})

	t.Run("uninitialized database", func(t *testing.T) {
		tc := newTestCLI(t)
		tc.writeDotEnv(t, allRequiredDotEnv)
		_, _, err := tc.run(t, "pitch", "--lead-id", "1", "--channel", "whatsapp", "--json")
		if err == nil || !strings.Contains(err.Error(), "arx init") {
			t.Fatalf("error = %v, want arx init hint", err)
		}
	})

	t.Run("lead status and missing demo", func(t *testing.T) {
		tc := newTestCLI(t)
		st := setupLeadCLI(t, tc)
		if _, err := st.UpsertLead(context.Background(), auditedLeadFixture("Not Demo Ready")); err != nil {
			t.Fatal(err)
		}
		noDemo := pitchReadyLeadFixture("No Demo URL")
		noDemo.DemoURL = ""
		noDemo.Phone = "9123456780"
		if _, err := st.UpsertLead(context.Background(), noDemo); err != nil {
			t.Fatal(err)
		}
		srv := mockGroqPitch(t, "x", "y")
		tc.app.GroqBaseURL = srv.URL

		for _, id := range []string{"1", "2", "999"} {
			stdout, _, err := tc.run(t, "pitch", "--lead-id", id, "--channel", "whatsapp", "--json")
			if err == nil {
				t.Errorf("lead %s error = nil, want error", id)
			}
			if stdout != "" {
				t.Errorf("lead %s stdout = %q, want empty", id, stdout)
			}
		}
	})

	t.Run("AI failure leaves lead unchanged", func(t *testing.T) {
		tc := newTestCLI(t)
		st := setupLeadCLI(t, tc)
		lead, err := st.UpsertLead(context.Background(), pitchReadyLeadFixture("Ink Active"))
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "groq down", http.StatusInternalServerError)
		}))
		defer srv.Close()
		tc.app.GroqBaseURL = srv.URL

		stdout, _, err := tc.run(t, "pitch", "--lead-id", "1", "--channel", "whatsapp", "--json")
		if err == nil {
			t.Fatal("pitch error = nil, want Groq failure")
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want empty", stdout)
		}
		stored, found, err := st.GetLead(context.Background(), lead.ID)
		if err != nil || !found {
			t.Fatalf("GetLead = found %t err %v", found, err)
		}
		if stored.Status != store.StatusDemoReady {
			t.Errorf("status = %q, want unchanged DEMO_READY", stored.Status)
		}
	})
}
