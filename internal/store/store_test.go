package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "nested", "arx.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	return s
}

func TestOpenAndMigrate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "deep", "nested", "arx.db")

	s, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	tables := []string{"leads", "credit_ledger", "model_cooldowns", "pitches"}
	for _, table := range tables {
		var count int
		err := s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table,
		).Scan(&count)
		if err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Errorf("table %s count = %d, want 1", table, count)
		}
	}

	indexes := []string{
		"idx_leads_status",
		"idx_leads_arena_city",
		"idx_leads_leak_score",
		"idx_credit_ledger_provider_month",
		"idx_credit_ledger_month_key",
		"idx_model_cooldowns_reset_at",
		"idx_pitches_lead_id",
		"idx_pitches_created_at",
	}
	for _, index := range indexes {
		var count int
		err := s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, index,
		).Scan(&count)
		if err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Errorf("index %s count = %d, want 1", index, count)
		}
	}

	var version int
	if err := s.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 1 {
		t.Errorf("user_version = %d, want 1", version)
	}

	var foreignKeys int
	if err := s.db.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&foreignKeys); err != nil {
		t.Fatal(err)
	}
	if foreignKeys != 1 {
		t.Errorf("foreign_keys = %d, want 1", foreignKeys)
	}

	if _, err := s.UpsertLead(ctx, Lead{Arena: 1, Name: "Persisted", City: "Goa", Phone: "1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("reopen Open() error = %v", err)
	}
	defer reopened.Close()

	if err := reopened.Migrate(ctx); err != nil {
		t.Fatalf("idempotent Migrate() error = %v", err)
	}
	counts, err := reopened.CountLeadsByStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts[StatusHunted] != 1 {
		t.Errorf("HUNTED count after reopen = %d, want 1", counts[StatusHunted])
	}
}

func TestUpsertLeadAndGetLead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openTestStore(t)

	current := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return current }

	lat, lng := 15.5999, 73.8247
	first, err := s.UpsertLead(ctx, Lead{
		Arena:  1,
		Niche:  "tattoo",
		Name:   "  Ink House  ",
		City:   " Assagao ",
		Phone:  " +919999999999 ",
		Lat:    &lat,
		Lng:    &lng,
		Source: "geo",
	})
	if err != nil {
		t.Fatalf("first UpsertLead() error = %v", err)
	}
	if first.ID <= 0 {
		t.Errorf("first ID = %d, want positive", first.ID)
	}
	if first.Name != "Ink House" || first.City != "Assagao" || first.Phone != "+919999999999" {
		t.Errorf("trimmed identity = %q/%q/%q", first.Name, first.City, first.Phone)
	}
	if first.Status != StatusHunted {
		t.Errorf("default Status = %q, want HUNTED", first.Status)
	}
	wantCreated := "2026-12-23T09:00:00Z"
	if first.CreatedAt != wantCreated || first.UpdatedAt != wantCreated {
		t.Errorf("timestamps = %q/%q, want %q", first.CreatedAt, first.UpdatedAt, wantCreated)
	}

	current = current.Add(time.Hour)
	second, err := s.UpsertLead(ctx, Lead{
		Arena:               1,
		Niche:               "",
		Name:                "Ink House",
		City:                "Assagao",
		Phone:               "+919999999999",
		Instagram:           "inkhouse",
		Website:             "https://inkhouse.example",
		Source:              "web",
		PrecheckJSON:        `{"missing_viewport":true}`,
		LeakScore:           88,
		PainPoint:           "Sending high-ticket traffic to raw IG DMs",
		RecommendedTemplate: "estimator",
		RecommendedPriceINR: 6500,
		DemoURL:             "https://demo.example/demo/ink-house",
		Status:              StatusAudited,
	})
	if err != nil {
		t.Fatalf("second UpsertLead() error = %v", err)
	}
	if second.ID != first.ID {
		t.Errorf("second ID = %d, want existing ID %d", second.ID, first.ID)
	}
	if second.Status != StatusHunted {
		t.Errorf("status after re-hunt = %q, want HUNTED preserved", second.Status)
	}
	if second.CreatedAt != wantCreated {
		t.Errorf("CreatedAt = %q, want preserved %q", second.CreatedAt, wantCreated)
	}
	if second.UpdatedAt != "2026-12-23T10:00:00Z" {
		t.Errorf("UpdatedAt = %q, want 2026-12-23T10:00:00Z", second.UpdatedAt)
	}

	stored, found, err := s.GetLead(ctx, first.ID)
	if err != nil {
		t.Fatalf("GetLead() error = %v", err)
	}
	if !found {
		t.Fatal("GetLead() found = false, want true")
	}
	if stored.Niche != "tattoo" {
		t.Errorf("Niche = %q, want preserved tattoo", stored.Niche)
	}
	if stored.Website != "https://inkhouse.example" || stored.Instagram != "inkhouse" {
		t.Errorf("enriched fields = %q/%q", stored.Website, stored.Instagram)
	}
	if stored.LeakScore != 88 || stored.RecommendedPriceINR != 6500 || stored.PainPoint == "" {
		t.Errorf("scored fields = score %d, price %d, pain %q", stored.LeakScore, stored.RecommendedPriceINR, stored.PainPoint)
	}
	if stored.Lat == nil || *stored.Lat != lat || stored.Lng == nil || *stored.Lng != lng {
		t.Errorf("lat/lng = %v/%v, want %v/%v", stored.Lat, stored.Lng, lat, lng)
	}
	if stored.Status != StatusHunted {
		t.Errorf("stored status = %q, want HUNTED", stored.Status)
	}

	current = current.Add(time.Hour)
	third, err := s.UpsertLead(ctx, Lead{
		Arena:        1,
		Name:         "Ink House",
		City:         "Assagao",
		Phone:        "+919999999999",
		LeakScore:    40,
		PrecheckJSON: "{}",
	})
	if err != nil {
		t.Fatalf("third UpsertLead() error = %v", err)
	}
	if third.ID != first.ID {
		t.Errorf("third ID = %d, want %d", third.ID, first.ID)
	}
	stored, found, err = s.GetLead(ctx, first.ID)
	if err != nil || !found {
		t.Fatalf("GetLead() = found %t, err %v", found, err)
	}
	if stored.Website != "https://inkhouse.example" {
		t.Errorf("Website = %q, want existing value preserved", stored.Website)
	}
	if stored.LeakScore != 88 {
		t.Errorf("LeakScore = %d, want higher existing score 88 preserved", stored.LeakScore)
	}
	if stored.PrecheckJSON != `{"missing_viewport":true}` {
		t.Errorf("PrecheckJSON = %q, want existing value preserved", stored.PrecheckJSON)
	}

	counts, err := s.CountLeadsByStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts[StatusHunted] != 1 {
		t.Errorf("HUNTED count = %d, want 1 after deduplicated upserts", counts[StatusHunted])
	}

	if _, found, err := s.GetLead(ctx, 999999); err != nil || found {
		t.Errorf("GetLead(missing) = found %t, err %v; want false, nil", found, err)
	}
}

func TestUpsertLeadValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openTestStore(t)

	valid := Lead{Arena: 1, Name: "Valid", City: "Goa", Phone: "1"}
	tests := []struct {
		name   string
		mutate func(*Lead)
	}{
		{name: "arena below range", mutate: func(l *Lead) { l.Arena = 0 }},
		{name: "arena above range", mutate: func(l *Lead) { l.Arena = 5 }},
		{name: "empty name", mutate: func(l *Lead) { l.Name = "   " }},
		{name: "invalid status", mutate: func(l *Lead) { l.Status = "NEW" }},
		{name: "negative leak score", mutate: func(l *Lead) { l.LeakScore = -1 }},
		{name: "leak score too high", mutate: func(l *Lead) { l.LeakScore = 101 }},
		{name: "price below floor", mutate: func(l *Lead) { l.RecommendedPriceINR = 5000 }},
		{name: "price above ceiling", mutate: func(l *Lead) { l.RecommendedPriceINR = 10000 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			lead := valid
			tt.mutate(&lead)
			if _, err := s.UpsertLead(ctx, lead); err == nil {
				t.Fatalf("UpsertLead(%+v) error = nil, want validation error", lead)
			}
		})
	}
}

func TestLeadSchemaConstraintsAndPitches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openTestStore(t)

	result, err := s.db.ExecContext(ctx,
		`INSERT INTO leads (arena, name, city, phone) VALUES (1, 'Raw', 'Goa', '')`)
	if err != nil {
		t.Fatalf("valid raw insert error = %v", err)
	}
	leadID, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		sql  string
		args []any
	}{
		{
			name: "duplicate unique key",
			sql:  `INSERT INTO leads (arena, name, city, phone) VALUES (?, ?, ?, ?)`,
			args: []any{1, "Raw", "Goa", ""},
		},
		{
			name: "invalid arena",
			sql:  `INSERT INTO leads (arena, name, city, phone) VALUES (?, ?, ?, ?)`,
			args: []any{5, "Bad Arena", "Goa", "1"},
		},
		{
			name: "invalid status",
			sql:  `INSERT INTO leads (arena, name, city, phone, status) VALUES (?, ?, ?, ?, ?)`,
			args: []any{1, "Bad Status", "Goa", "2", "NEW"},
		},
		{
			name: "price below sweet spot",
			sql:  `INSERT INTO leads (arena, name, city, phone, recommended_price_inr) VALUES (?, ?, ?, ?, ?)`,
			args: []any{1, "Cheap", "Goa", "3", 5000},
		},
		{
			name: "price above sweet spot",
			sql:  `INSERT INTO leads (arena, name, city, phone, recommended_price_inr) VALUES (?, ?, ?, ?, ?)`,
			args: []any{1, "Expensive", "Goa", "4", 10000},
		},
		{
			name: "leak score out of range",
			sql:  `INSERT INTO leads (arena, name, city, phone, leak_score) VALUES (?, ?, ?, ?, ?)`,
			args: []any{1, "Bad Score", "Goa", "5", 101},
		},
		{
			name: "empty name",
			sql:  `INSERT INTO leads (arena, name, city, phone) VALUES (?, ?, ?, ?)`,
			args: []any{1, "  ", "Goa", "6"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := s.db.ExecContext(ctx, tt.sql, tt.args...); err == nil {
				t.Fatal("ExecContext() error = nil, want constraint error")
			}
		})
	}

	if _, err := s.AddPitch(ctx, Pitch{
		LeadID: 999999, Channel: "whatsapp", ScriptText: "hello",
	}); err == nil {
		t.Fatal("AddPitch(missing lead) error = nil, want foreign key error")
	}

	pitchID, err := s.AddPitch(ctx, Pitch{
		LeadID: leadID, Channel: "whatsapp", ScriptText: "Hi, here is your preview", DeepLink: "https://wa.me/91",
	})
	if err != nil {
		t.Fatalf("AddPitch() error = %v", err)
	}
	if pitchID <= 0 {
		t.Errorf("pitch ID = %d, want positive", pitchID)
	}

	var pitchCount int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pitches WHERE lead_id = ?`, leadID).Scan(&pitchCount); err != nil {
		t.Fatal(err)
	}
	if pitchCount != 1 {
		t.Errorf("pitch count = %d, want 1", pitchCount)
	}

	if _, err := s.db.ExecContext(ctx, `DELETE FROM leads WHERE id = ?`, leadID); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pitches WHERE lead_id = ?`, leadID).Scan(&pitchCount); err != nil {
		t.Fatal(err)
	}
	if pitchCount != 0 {
		t.Errorf("pitch count after lead delete = %d, want 0 (cascade)", pitchCount)
	}
}

func TestAddPitchValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openTestStore(t)
	lead, err := s.UpsertLead(ctx, Lead{Arena: 2, Name: "Cafe", City: "Pune", Phone: "1"})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name  string
		pitch Pitch
	}{
		{name: "zero lead id", pitch: Pitch{LeadID: 0, Channel: "whatsapp", ScriptText: "x"}},
		{name: "invalid channel", pitch: Pitch{LeadID: lead.ID, Channel: "sms", ScriptText: "x"}},
		{name: "empty script", pitch: Pitch{LeadID: lead.ID, Channel: "ig", ScriptText: "  "}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := s.AddPitch(ctx, tt.pitch); err == nil {
				t.Fatal("AddPitch() error = nil, want validation error")
			}
		})
	}
}

func TestCountLeadsByStatus(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openTestStore(t)

	leads := []Lead{
		{Arena: 1, Name: "A", City: "Goa", Phone: "1", Status: StatusHunted},
		{Arena: 2, Name: "B", City: "Goa", Phone: "2", Status: StatusHunted},
		{Arena: 3, Name: "C", City: "Pune", Phone: "3", Status: StatusAudited},
		{Arena: 4, Name: "D", City: "Pune", Phone: "4", Status: StatusSkipped},
	}
	for _, lead := range leads {
		if _, err := s.UpsertLead(ctx, lead); err != nil {
			t.Fatal(err)
		}
	}

	counts, err := s.CountLeadsByStatus(ctx)
	if err != nil {
		t.Fatalf("CountLeadsByStatus() error = %v", err)
	}
	want := map[Status]int{
		StatusHunted:     2,
		StatusPrechecked: 0,
		StatusAudited:    1,
		StatusDemoReady:  0,
		StatusPitched:    0,
		StatusUPILock:    0,
		StatusClosed:     0,
		StatusSkipped:    1,
	}
	for _, status := range PipelineStatuses() {
		if counts[status] != want[status] {
			t.Errorf("counts[%s] = %d, want %d", status, counts[status], want[status])
		}
	}
}

func TestCreditLedger(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openTestStore(t)
	current := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return current }

	entries := []struct {
		provider string
		endpoint string
		credits  int
		month    string
	}{
		{provider: ProviderContextDev, endpoint: "search", credits: 10, month: "2026-12"},
		{provider: ProviderContextDev, endpoint: "scrape", credits: 5, month: "2026-12"},
		{provider: "openai", endpoint: "chat", credits: 100, month: "2026-12"},
		{provider: ProviderContextDev, endpoint: "search", credits: 7, month: "2026-11"},
	}
	for _, entry := range entries {
		if err := s.AddCreditUsage(ctx, entry.provider, entry.endpoint, entry.credits, entry.month); err != nil {
			t.Fatalf("AddCreditUsage(%+v) error = %v", entry, err)
		}
	}

	tests := []struct {
		name     string
		provider string
		month    string
		want     int
	}{
		{name: "current month context dev", provider: ProviderContextDev, month: "2026-12", want: 15},
		{name: "previous month context dev", provider: ProviderContextDev, month: "2026-11", want: 7},
		{name: "other provider", provider: "openai", month: "2026-12", want: 100},
		{name: "no usage", provider: ProviderContextDev, month: "2027-01", want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.CreditsUsed(ctx, tt.provider, tt.month)
			if err != nil {
				t.Fatalf("CreditsUsed() error = %v", err)
			}
			if got != tt.want {
				t.Errorf("CreditsUsed(%q, %q) = %d, want %d", tt.provider, tt.month, got, tt.want)
			}
		})
	}

	var createdAt string
	if err := s.db.QueryRowContext(ctx, `SELECT created_at FROM credit_ledger ORDER BY id LIMIT 1`).Scan(&createdAt); err != nil {
		t.Fatal(err)
	}
	if createdAt != "2026-12-23T09:00:00Z" {
		t.Errorf("credit_ledger.created_at = %q, want injected clock value", createdAt)
	}

	invalid := []struct {
		name     string
		provider string
		endpoint string
		credits  int
		month    string
	}{
		{name: "empty provider", provider: "", endpoint: "search", credits: 1, month: "2026-12"},
		{name: "empty endpoint", provider: ProviderContextDev, endpoint: "", credits: 1, month: "2026-12"},
		{name: "negative credits", provider: ProviderContextDev, endpoint: "search", credits: -1, month: "2026-12"},
		{name: "short month", provider: ProviderContextDev, endpoint: "search", credits: 1, month: "2026-1"},
		{name: "invalid month", provider: ProviderContextDev, endpoint: "search", credits: 1, month: "2026-13"},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			if err := s.AddCreditUsage(ctx, tt.provider, tt.endpoint, tt.credits, tt.month); err == nil {
				t.Fatal("AddCreditUsage() error = nil, want validation error")
			}
		})
	}
}

func TestModelCooldowns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openTestStore(t)
	current := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return current }

	if _, found, err := s.GetModelCooldown(ctx, "openai/gpt-oss-120b"); err != nil || found {
		t.Fatalf("GetModelCooldown(missing) = found %t, err %v; want false, nil", found, err)
	}

	if err := s.UpsertModelCooldown(ctx, ModelCooldown{
		ModelID:           "openai/gpt-oss-120b",
		RemainingTokens:   100,
		RemainingRequests: 50,
		ResetAt:           "2026-12-23T11:00:00+05:30",
		LastError:         "429",
	}); err != nil {
		t.Fatalf("UpsertModelCooldown() error = %v", err)
	}

	got, found, err := s.GetModelCooldown(ctx, "openai/gpt-oss-120b")
	if err != nil || !found {
		t.Fatalf("GetModelCooldown() = found %t, err %v", found, err)
	}
	if got.RemainingTokens != 100 || got.RemainingRequests != 50 || got.LastError != "429" {
		t.Errorf("cooldown = %+v, want tokens 100, requests 50, error 429", got)
	}
	if got.ResetAt != "2026-12-23T05:30:00Z" {
		t.Errorf("ResetAt = %q, want normalized UTC 2026-12-23T05:30:00Z", got.ResetAt)
	}
	if got.UpdatedAt != "2026-12-23T09:00:00Z" {
		t.Errorf("UpdatedAt = %q, want injected clock value", got.UpdatedAt)
	}

	current = current.Add(2 * time.Minute)
	if err := s.UpsertModelCooldown(ctx, ModelCooldown{
		ModelID:           "openai/gpt-oss-120b",
		RemainingTokens:   7000,
		RemainingRequests: 900,
		ResetAt:           "2026-12-23T10:02:00Z",
	}); err != nil {
		t.Fatalf("second UpsertModelCooldown() error = %v", err)
	}
	if err := s.UpsertModelCooldown(ctx, ModelCooldown{
		ModelID:           "qwen/qwen3.8-27b",
		RemainingTokens:   8000,
		RemainingRequests: 1000,
	}); err != nil {
		t.Fatalf("third UpsertModelCooldown() error = %v", err)
	}

	list, err := s.ListModelCooldowns(ctx)
	if err != nil {
		t.Fatalf("ListModelCooldowns() error = %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("len(ListModelCooldowns()) = %d, want 2", len(list))
	}
	if list[0].ModelID != "openai/gpt-oss-120b" || list[1].ModelID != "qwen/qwen3.8-27b" {
		t.Errorf("cooldown order = %q, %q; want sorted by model_id", list[0].ModelID, list[1].ModelID)
	}
	if list[0].RemainingTokens != 7000 || list[0].UpdatedAt != "2026-12-23T09:02:00Z" || list[0].LastError != "" {
		t.Errorf("updated cooldown = %+v, want refreshed values", list[0])
	}

	invalid := []struct {
		name     string
		cooldown ModelCooldown
	}{
		{name: "empty model id", cooldown: ModelCooldown{}},
		{name: "negative tokens", cooldown: ModelCooldown{ModelID: "m", RemainingTokens: -1}},
		{name: "negative requests", cooldown: ModelCooldown{ModelID: "m", RemainingRequests: -1}},
		{name: "invalid reset_at", cooldown: ModelCooldown{ModelID: "m", ResetAt: "tomorrow"}},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			if err := s.UpsertModelCooldown(ctx, tt.cooldown); err == nil {
				t.Fatal("UpsertModelCooldown() error = nil, want validation error")
			}
		})
	}
}

func TestMonthKey(t *testing.T) {
	t.Parallel()
	ist := time.FixedZone("IST", 5*60*60+30*60)
	tests := []struct {
		name string
		time time.Time
		want string
	}{
		{name: "december utc", time: time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC), want: "2026-12"},
		{name: "ist stays same month", time: time.Date(2026, 12, 31, 23, 30, 0, 0, ist), want: "2026-12"},
		{name: "ist new year is previous utc month", time: time.Date(2027, 1, 1, 2, 0, 0, 0, ist), want: "2026-12"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := MonthKey(tt.time); got != tt.want {
				t.Errorf("MonthKey(%v) = %q, want %q", tt.time, got, tt.want)
			}
		})
	}
}

func TestOpenRejectsEmptyPath(t *testing.T) {
	t.Parallel()
	if _, err := Open(context.Background(), "  "); err == nil {
		t.Fatal("Open(empty) error = nil, want error")
	}
}
