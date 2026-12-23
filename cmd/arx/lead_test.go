package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arxoial/arxoial/internal/store"
)

func setupLeadCLI(t *testing.T, tc *testCLI) *store.Store {
	t.Helper()
	tc.writeDotEnv(t, allRequiredDotEnv)
	if _, _, err := tc.run(t, "init", "--json"); err != nil {
		t.Fatalf("init error = %v", err)
	}
	st, err := store.Open(context.Background(), filepath.Join(tc.homeDir, ".arxoial", "arxoial.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestLeadUpdateJSON(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	st := setupLeadCLI(t, tc)
	lead, err := st.UpsertLead(context.Background(), auditedLeadFixture("Ink Active"))
	if err != nil {
		t.Fatal(err)
	}

	stdout, stderr, err := tc.run(t, "lead", "update", "--lead-id", "1", "--status", "UPI_LOCK", "--json")
	if err != nil {
		t.Fatalf("lead update --json error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	var result leadUpdateResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	if result.LeadID != lead.ID || result.LeadName != "Ink Active" {
		t.Errorf("result = %+v", result)
	}
	if result.PreviousStatus != string(store.StatusAudited) || result.Status != string(store.StatusUPILock) {
		t.Errorf("statuses = %q -> %q, want AUDITED -> UPI_LOCK", result.PreviousStatus, result.Status)
	}

	stored, found, err := st.GetLead(context.Background(), lead.ID)
	if err != nil || !found {
		t.Fatalf("GetLead = found %t err %v", found, err)
	}
	if stored.Status != store.StatusUPILock {
		t.Errorf("stored status = %q, want UPI_LOCK", stored.Status)
	}
}

func TestLeadUpdateHumanOutput(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	st := setupLeadCLI(t, tc)
	lead, err := st.UpsertLead(context.Background(), auditedLeadFixture("Ink Active"))
	if err != nil {
		t.Fatal(err)
	}

	stdout, stderr, err := tc.run(t, "lead", "update", "--lead-id", "1", "--status", "CLOSED")
	if err != nil {
		t.Fatalf("lead update error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	for _, want := range []string{
		"arx lead update",
		"lead: Ink Active (id=" + jsonNumber(lead.ID) + ")",
		"status: AUDITED -> CLOSED",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}
}

func TestLeadUpdateValidationAndErrors(t *testing.T) {
	t.Parallel()

	t.Run("flag validation", func(t *testing.T) {
		tc := newTestCLI(t)
		setupLeadCLI(t, tc)
		for _, args := range [][]string{
			{"lead", "update"},
			{"lead", "update", "--lead-id", "0", "--status", "CLOSED"},
			{"lead", "update", "--lead-id", "-1", "--status", "CLOSED"},
			{"lead", "update", "--lead-id", "1", "--status", "PITCHED"},
			{"lead", "update", "--lead-id", "1", "--status", "NOPE"},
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

	t.Run("missing lead", func(t *testing.T) {
		tc := newTestCLI(t)
		setupLeadCLI(t, tc)
		stdout, _, err := tc.run(t, "lead", "update", "--lead-id", "999", "--status", "SKIPPED", "--json")
		if err == nil {
			t.Fatal("lead update error = nil, want missing lead error")
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want empty", stdout)
		}
	})

	t.Run("uninitialized database", func(t *testing.T) {
		tc := newTestCLI(t)
		tc.writeDotEnv(t, allRequiredDotEnv)
		_, _, err := tc.run(t, "lead", "update", "--lead-id", "1", "--status", "SKIPPED", "--json")
		if err == nil || !strings.Contains(err.Error(), "arx init") {
			t.Fatalf("error = %v, want arx init hint", err)
		}
	})
}
