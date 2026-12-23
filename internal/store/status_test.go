package store

import (
	"context"
	"testing"
	"time"
)

func TestUpdateLeadStatus(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openTestStore(t)
	current := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return current }

	lead, err := s.UpsertLead(ctx, Lead{
		Arena:  1,
		Niche:  "tattoo",
		Name:   "Ink Active",
		City:   "Goa",
		Status: StatusDemoReady,
	})
	if err != nil {
		t.Fatalf("UpsertLead() error = %v", err)
	}

	current = current.Add(2 * time.Minute)
	if err := s.UpdateLeadStatus(ctx, lead.ID, StatusUPILock); err != nil {
		t.Fatalf("UpdateLeadStatus() error = %v", err)
	}
	got, found, err := s.GetLead(ctx, lead.ID)
	if err != nil || !found {
		t.Fatalf("GetLead() = found %t, err %v", found, err)
	}
	if got.Status != StatusUPILock {
		t.Errorf("Status = %q, want %q", got.Status, StatusUPILock)
	}
	if got.UpdatedAt != "2026-12-23T10:02:00Z" {
		t.Errorf("UpdatedAt = %q, want 2026-12-23T10:02:00Z", got.UpdatedAt)
	}
	if got.CreatedAt != lead.CreatedAt {
		t.Errorf("CreatedAt = %q, want preserved %q", got.CreatedAt, lead.CreatedAt)
	}

	if err := s.UpdateLeadStatus(ctx, lead.ID, Status("NOPE")); err == nil {
		t.Error("invalid status error = nil, want error")
	}
	if err := s.UpdateLeadStatus(ctx, 0, StatusClosed); err == nil {
		t.Error("zero lead id error = nil, want error")
	}
	if err := s.UpdateLeadStatus(ctx, 99999, StatusSkipped); err == nil {
		t.Error("missing lead error = nil, want error")
	}
}
