package store

import (
	"context"
	"testing"
	"time"
)

func TestUpdateLeadDemo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openTestStore(t)
	current := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return current }

	lead, err := s.UpsertLead(ctx, Lead{
		Arena:               1,
		Niche:               "tattoo",
		Name:                "Ink Active",
		City:                "Goa",
		Website:             "https://ink.example",
		Status:              StatusAudited,
		PainPoint:           "No price filter",
		RecommendedTemplate: "estimator",
		RecommendedPriceINR: 6500,
		PrecheckJSON:        `{"needs_teardown":true}`,
	})
	if err != nil {
		t.Fatalf("UpsertLead() error = %v", err)
	}

	current = current.Add(time.Minute)
	demoURL := "https://demo.example.workers.dev/demo/ink-active-abc123"
	if err := s.UpdateLeadDemo(ctx, lead.ID, demoURL, StatusDemoReady); err != nil {
		t.Fatalf("UpdateLeadDemo() error = %v", err)
	}
	got, found, err := s.GetLead(ctx, lead.ID)
	if err != nil || !found {
		t.Fatalf("GetLead() = found %t, err %v", found, err)
	}
	if got.DemoURL != demoURL {
		t.Errorf("DemoURL = %q, want %q", got.DemoURL, demoURL)
	}
	if got.Status != StatusDemoReady {
		t.Errorf("Status = %q, want %q", got.Status, StatusDemoReady)
	}
	if got.CreatedAt != lead.CreatedAt {
		t.Errorf("CreatedAt = %q, want preserved %q", got.CreatedAt, lead.CreatedAt)
	}
	if got.UpdatedAt != "2026-12-23T10:01:00Z" {
		t.Errorf("UpdatedAt = %q, want 2026-12-23T10:01:00Z", got.UpdatedAt)
	}
	if got.PainPoint != "No price filter" || got.RecommendedPriceINR != 6500 || got.PrecheckJSON != `{"needs_teardown":true}` {
		t.Errorf("audit fields changed: %+v", got)
	}

	if err := s.UpdateLeadDemo(ctx, lead.ID, "  ", StatusDemoReady); err == nil {
		t.Error("blank demo URL error = nil, want error")
	}
	if err := s.UpdateLeadDemo(ctx, lead.ID, "ftp://bad", StatusDemoReady); err == nil {
		t.Error("non-http demo URL error = nil, want error")
	}
	if err := s.UpdateLeadDemo(ctx, lead.ID, demoURL, "NOPE"); err == nil {
		t.Error("invalid status error = nil, want error")
	}
	if err := s.UpdateLeadDemo(ctx, 0, demoURL, StatusDemoReady); err == nil {
		t.Error("zero lead id error = nil, want error")
	}
	if err := s.UpdateLeadDemo(ctx, 99999, demoURL, StatusDemoReady); err == nil {
		t.Error("missing lead error = nil, want error")
	}
}
