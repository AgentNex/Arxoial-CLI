// Package store owns the pure-Go SQLite database used by arxoial.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// ProviderContextDev is the provider key used for Context.dev credit entries.
const ProviderContextDev = "context.dev"

// Status is a lead's position in the outreach pipeline.
type Status string

const (
	StatusHunted     Status = "HUNTED"
	StatusPrechecked Status = "PRECHECKED"
	StatusAudited    Status = "AUDITED"
	StatusDemoReady  Status = "DEMO_READY"
	StatusPitched    Status = "PITCHED"
	StatusUPILock    Status = "UPI_LOCK"
	StatusClosed     Status = "CLOSED"
	StatusSkipped    Status = "SKIPPED"
)

var pipelineStatuses = []Status{
	StatusHunted,
	StatusPrechecked,
	StatusAudited,
	StatusDemoReady,
	StatusPitched,
	StatusUPILock,
	StatusClosed,
	StatusSkipped,
}

// PipelineStatuses returns every valid lead status in pipeline order.
func PipelineStatuses() []Status {
	out := make([]Status, len(pipelineStatuses))
	copy(out, pipelineStatuses)
	return out
}

// Valid reports whether s is a known pipeline status.
func (s Status) Valid() bool {
	for _, status := range pipelineStatuses {
		if s == status {
			return true
		}
	}
	return false
}

// Lead is a prospect stored in the leads table.
type Lead struct {
	ID                  int64    `json:"id"`
	Arena               int      `json:"arena"`
	Niche               string   `json:"niche"`
	Name                string   `json:"name"`
	City                string   `json:"city"`
	Phone               string   `json:"phone"`
	Instagram           string   `json:"instagram"`
	Email               string   `json:"email"`
	Website             string   `json:"website"`
	Lat                 *float64 `json:"lat,omitempty"`
	Lng                 *float64 `json:"lng,omitempty"`
	Source              string   `json:"source"`
	PrecheckJSON        string   `json:"precheck_json"`
	LeakScore           int      `json:"leak_score"`
	PainPoint           string   `json:"pain_point"`
	RecommendedTemplate string   `json:"recommended_template"`
	RecommendedPriceINR int      `json:"recommended_price_inr"`
	DemoURL             string   `json:"demo_url"`
	Status              Status   `json:"status"`
	CreatedAt           string   `json:"created_at"`
	UpdatedAt           string   `json:"updated_at"`
}

// ModelCooldown is the persisted quota/cooldown state for a Groq model.
type ModelCooldown struct {
	ModelID           string `json:"model_id"`
	RemainingTokens   int    `json:"remaining_tokens"`
	RemainingRequests int    `json:"remaining_requests"`
	ResetAt           string `json:"reset_at"`
	LastError         string `json:"last_error"`
	UpdatedAt         string `json:"updated_at"`
}

// Pitch is an outreach script logged against a lead.
type Pitch struct {
	ID         int64  `json:"id"`
	LeadID     int64  `json:"lead_id"`
	Channel    string `json:"channel"`
	ScriptText string `json:"script_text"`
	DeepLink   string `json:"deep_link"`
	CreatedAt  string `json:"created_at"`
}

// Store wraps the SQLite connection pool.
type Store struct {
	db   *sql.DB
	path string
	now  func() time.Time
}

// Open opens (creating if needed) the SQLite database at path and applies all
// pending migrations. The driver is modernc.org/sqlite, which is pure Go and
// requires no CGO.
func Open(ctx context.Context, path string) (*Store, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("database path is empty")
	}

	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("creating database directory for %s: %w", path, err)
		}
	}

	dsn, err := sqliteDSN(path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("opening sqlite database %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("connecting to sqlite database %s: %w", path, err)
	}

	s := &Store{db: db, path: path, now: time.Now}
	if err := s.Migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func sqliteDSN(path string) (string, error) {
	if path == ":memory:" {
		return "file::memory:?cache=shared&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)", nil
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolving database path %s: %w", path, err)
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(absPath)}
	q := url.Values{}
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Close closes the underlying database handle.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Path returns the database path this store was opened with.
func (s *Store) Path() string {
	return s.path
}

func (s *Store) nowUTC() time.Time {
	if s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

// MonthKey returns the UTC YYYY-MM key used by credit_ledger.
func MonthKey(t time.Time) string {
	return t.UTC().Format("2006-01")
}

// UpsertLead inserts a lead or enriches the existing row with the same
// (name, city, phone) key. Existing pipeline status and created_at are
// preserved so re-hunting never regresses progress.
func (s *Store) UpsertLead(ctx context.Context, lead Lead) (Lead, error) {
	lead.Name = strings.TrimSpace(lead.Name)
	lead.City = strings.TrimSpace(lead.City)
	lead.Phone = strings.TrimSpace(lead.Phone)
	lead.Niche = strings.TrimSpace(lead.Niche)
	lead.Instagram = strings.TrimSpace(lead.Instagram)
	lead.Email = strings.TrimSpace(lead.Email)
	lead.Website = strings.TrimSpace(lead.Website)
	lead.Source = strings.TrimSpace(lead.Source)
	lead.PainPoint = strings.TrimSpace(lead.PainPoint)
	lead.RecommendedTemplate = strings.TrimSpace(lead.RecommendedTemplate)
	lead.DemoURL = strings.TrimSpace(lead.DemoURL)

	if lead.Arena < 1 || lead.Arena > 4 {
		return Lead{}, fmt.Errorf("lead arena must be between 1 and 4, got %d", lead.Arena)
	}
	if lead.Name == "" {
		return Lead{}, errors.New("lead name is required")
	}
	if lead.Status == "" {
		lead.Status = StatusHunted
	}
	if !lead.Status.Valid() {
		return Lead{}, fmt.Errorf("invalid lead status %q", lead.Status)
	}
	if lead.LeakScore < 0 || lead.LeakScore > 100 {
		return Lead{}, fmt.Errorf("leak score must be between 0 and 100, got %d", lead.LeakScore)
	}
	if lead.RecommendedPriceINR != 0 && (lead.RecommendedPriceINR < 5500 || lead.RecommendedPriceINR > 9500) {
		return Lead{}, fmt.Errorf("recommended price must be 0 or between 5500 and 9500 INR, got %d", lead.RecommendedPriceINR)
	}
	if strings.TrimSpace(lead.PrecheckJSON) == "" {
		lead.PrecheckJSON = "{}"
	}

	now := formatTime(s.nowUTC())
	const query = `
INSERT INTO leads (
    arena, niche, name, city, phone, instagram, email, website, lat, lng,
    source, precheck_json, leak_score, pain_point, recommended_template,
    recommended_price_inr, demo_url, status, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (name, city, phone) DO UPDATE SET
    arena = excluded.arena,
    niche = CASE WHEN excluded.niche <> '' THEN excluded.niche ELSE leads.niche END,
    instagram = CASE WHEN excluded.instagram <> '' THEN excluded.instagram ELSE leads.instagram END,
    email = CASE WHEN excluded.email <> '' THEN excluded.email ELSE leads.email END,
    website = CASE WHEN excluded.website <> '' THEN excluded.website ELSE leads.website END,
    lat = COALESCE(excluded.lat, leads.lat),
    lng = COALESCE(excluded.lng, leads.lng),
    source = CASE WHEN excluded.source <> '' THEN excluded.source ELSE leads.source END,
    precheck_json = CASE
        WHEN excluded.precheck_json <> '' AND excluded.precheck_json <> '{}' THEN excluded.precheck_json
        ELSE leads.precheck_json
    END,
    leak_score = CASE WHEN excluded.leak_score > leads.leak_score THEN excluded.leak_score ELSE leads.leak_score END,
    pain_point = CASE WHEN excluded.pain_point <> '' THEN excluded.pain_point ELSE leads.pain_point END,
    recommended_template = CASE
        WHEN excluded.recommended_template <> '' THEN excluded.recommended_template
        ELSE leads.recommended_template
    END,
    recommended_price_inr = CASE
        WHEN excluded.recommended_price_inr <> 0 THEN excluded.recommended_price_inr
        ELSE leads.recommended_price_inr
    END,
    demo_url = CASE WHEN excluded.demo_url <> '' THEN excluded.demo_url ELSE leads.demo_url END,
    updated_at = excluded.updated_at
RETURNING id, status, created_at, updated_at`

	err := s.db.QueryRowContext(ctx, query,
		lead.Arena, lead.Niche, lead.Name, lead.City, lead.Phone, lead.Instagram,
		lead.Email, lead.Website, floatArg(lead.Lat), floatArg(lead.Lng),
		lead.Source, lead.PrecheckJSON, lead.LeakScore, lead.PainPoint,
		lead.RecommendedTemplate, lead.RecommendedPriceINR, lead.DemoURL,
		lead.Status, now, now,
	).Scan(&lead.ID, &lead.Status, &lead.CreatedAt, &lead.UpdatedAt)
	if err != nil {
		return Lead{}, fmt.Errorf("upserting lead %q: %w", lead.Name, err)
	}
	return lead, nil
}

func floatArg(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

// GetLead returns one lead by id. The boolean is false when no row exists.
func (s *Store) GetLead(ctx context.Context, id int64) (Lead, bool, error) {
	var lead Lead
	var lat, lng sql.NullFloat64
	var status string
	err := s.db.QueryRowContext(ctx, `
SELECT id, arena, niche, name, city, phone, instagram, email, website, lat, lng,
       source, precheck_json, leak_score, pain_point, recommended_template,
       recommended_price_inr, demo_url, status, created_at, updated_at
FROM leads WHERE id = ?`, id,
	).Scan(
		&lead.ID, &lead.Arena, &lead.Niche, &lead.Name, &lead.City, &lead.Phone,
		&lead.Instagram, &lead.Email, &lead.Website, &lat, &lng, &lead.Source,
		&lead.PrecheckJSON, &lead.LeakScore, &lead.PainPoint, &lead.RecommendedTemplate,
		&lead.RecommendedPriceINR, &lead.DemoURL, &status, &lead.CreatedAt, &lead.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Lead{}, false, nil
	}
	if err != nil {
		return Lead{}, false, fmt.Errorf("getting lead %d: %w", id, err)
	}
	if lat.Valid {
		value := lat.Float64
		lead.Lat = &value
	}
	if lng.Valid {
		value := lng.Float64
		lead.Lng = &value
	}
	lead.Status = Status(status)
	return lead, true, nil
}

// ListLeadsByStatus returns every lead currently in status, ordered by id.
func (s *Store) ListLeadsByStatus(ctx context.Context, status Status) ([]Lead, error) {
	if !status.Valid() {
		return nil, fmt.Errorf("invalid lead status %q", status)
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, arena, niche, name, city, phone, instagram, email, website, lat, lng,
       source, precheck_json, leak_score, pain_point, recommended_template,
       recommended_price_inr, demo_url, status, created_at, updated_at
FROM leads WHERE status = ? ORDER BY id`, string(status))
	if err != nil {
		return nil, fmt.Errorf("listing leads with status %s: %w", status, err)
	}
	defer rows.Close()

	leads := make([]Lead, 0)
	for rows.Next() {
		lead, err := scanLead(rows)
		if err != nil {
			return nil, fmt.Errorf("scanning lead with status %s: %w", status, err)
		}
		leads = append(leads, lead)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating leads with status %s: %w", status, err)
	}
	return leads, nil
}

// UpdateLeadPrecheck stores Stage 1 pre-check findings and advances the lead's
// status (normally to PRECHECKED).
func (s *Store) UpdateLeadPrecheck(ctx context.Context, id int64, precheckJSON string, status Status) error {
	if id <= 0 {
		return fmt.Errorf("lead_id must be positive, got %d", id)
	}
	if !status.Valid() {
		return fmt.Errorf("invalid lead status %q", status)
	}
	precheckJSON = strings.TrimSpace(precheckJSON)
	if precheckJSON == "" {
		precheckJSON = "{}"
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE leads SET precheck_json = ?, status = ?, updated_at = ? WHERE id = ?`,
		precheckJSON, string(status), formatTime(s.nowUTC()), id)
	if err != nil {
		return fmt.Errorf("updating precheck for lead %d: %w", id, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("checking precheck update for lead %d: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("lead %d not found", id)
	}
	return nil
}

// UpdateLeadAudit stores Stage 2 scoring output, optionally updating the
// precheck_json payload (for example, to persist the generated WhatsApp hook),
// and advances the lead's status (normally to AUDITED).
func (s *Store) UpdateLeadAudit(ctx context.Context, id int64, precheckJSON string, leakScore int, painPoint, template string, priceINR int, status Status) error {
	if id <= 0 {
		return fmt.Errorf("lead_id must be positive, got %d", id)
	}
	if !status.Valid() {
		return fmt.Errorf("invalid lead status %q", status)
	}
	if leakScore < 0 || leakScore > 100 {
		return fmt.Errorf("leak score must be between 0 and 100, got %d", leakScore)
	}
	if priceINR != 0 && (priceINR < 5500 || priceINR > 9500) {
		return fmt.Errorf("recommended price must be 0 or between 5500 and 9500 INR, got %d", priceINR)
	}
	precheckJSON = strings.TrimSpace(precheckJSON)
	if precheckJSON == "" {
		precheckJSON = "{}"
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE leads
SET precheck_json = ?, leak_score = ?, pain_point = ?, recommended_template = ?,
    recommended_price_inr = ?, status = ?, updated_at = ?
WHERE id = ?`,
		precheckJSON, leakScore, strings.TrimSpace(painPoint), strings.TrimSpace(template),
		priceINR, string(status), formatTime(s.nowUTC()), id)
	if err != nil {
		return fmt.Errorf("updating audit for lead %d: %w", id, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("checking audit update for lead %d: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("lead %d not found", id)
	}
	return nil
}

// UpdateLeadDemo stores the generated preview URL and advances the lead's
// status (normally to DEMO_READY).
func (s *Store) UpdateLeadDemo(ctx context.Context, id int64, demoURL string, status Status) error {
	if id <= 0 {
		return fmt.Errorf("lead_id must be positive, got %d", id)
	}
	if !status.Valid() {
		return fmt.Errorf("invalid lead status %q", status)
	}
	demoURL = strings.TrimSpace(demoURL)
	if demoURL == "" {
		return errors.New("demo_url is required")
	}
	parsed, err := url.Parse(demoURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return fmt.Errorf("demo_url must be an http(s) URL, got %q", demoURL)
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE leads SET demo_url = ?, status = ?, updated_at = ? WHERE id = ?`,
		demoURL, string(status), formatTime(s.nowUTC()), id)
	if err != nil {
		return fmt.Errorf("updating demo for lead %d: %w", id, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("checking demo update for lead %d: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("lead %d not found", id)
	}
	return nil
}

// UpdateLeadStatus advances a lead to status without touching its other
// fields.
func (s *Store) UpdateLeadStatus(ctx context.Context, id int64, status Status) error {
	if id <= 0 {
		return fmt.Errorf("lead_id must be positive, got %d", id)
	}
	if !status.Valid() {
		return fmt.Errorf("invalid lead status %q", status)
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE leads SET status = ?, updated_at = ? WHERE id = ?`,
		string(status), formatTime(s.nowUTC()), id)
	if err != nil {
		return fmt.Errorf("updating status for lead %d: %w", id, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("checking status update for lead %d: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("lead %d not found", id)
	}
	return nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanLead(scanner rowScanner) (Lead, error) {
	var lead Lead
	var lat, lng sql.NullFloat64
	var status string
	err := scanner.Scan(
		&lead.ID, &lead.Arena, &lead.Niche, &lead.Name, &lead.City, &lead.Phone,
		&lead.Instagram, &lead.Email, &lead.Website, &lat, &lng, &lead.Source,
		&lead.PrecheckJSON, &lead.LeakScore, &lead.PainPoint, &lead.RecommendedTemplate,
		&lead.RecommendedPriceINR, &lead.DemoURL, &status, &lead.CreatedAt, &lead.UpdatedAt,
	)
	if err != nil {
		return Lead{}, err
	}
	if lat.Valid {
		value := lat.Float64
		lead.Lat = &value
	}
	if lng.Valid {
		value := lng.Float64
		lead.Lng = &value
	}
	lead.Status = Status(status)
	return lead, nil
}

// CountLeadsByStatus returns counts for every pipeline status, including
// statuses with zero leads.
func (s *Store) CountLeadsByStatus(ctx context.Context) (map[Status]int, error) {
	counts := make(map[Status]int, len(pipelineStatuses))
	for _, status := range pipelineStatuses {
		counts[status] = 0
	}

	rows, err := s.db.QueryContext(ctx, `SELECT status, COUNT(*) FROM leads GROUP BY status`)
	if err != nil {
		return nil, fmt.Errorf("counting leads by status: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return nil, fmt.Errorf("scanning lead status count: %w", err)
		}
		counts[Status(status)] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating lead status counts: %w", err)
	}
	return counts, nil
}

// AddCreditUsage appends one Context.dev (or other provider) spend entry.
func (s *Store) AddCreditUsage(ctx context.Context, provider, endpoint string, credits int, monthKey string) error {
	provider = strings.TrimSpace(provider)
	endpoint = strings.TrimSpace(endpoint)
	monthKey = strings.TrimSpace(monthKey)

	if provider == "" {
		return errors.New("credit provider is required")
	}
	if endpoint == "" {
		return errors.New("credit endpoint is required")
	}
	if credits < 0 {
		return fmt.Errorf("credits used must be non-negative, got %d", credits)
	}
	if !validMonthKey(monthKey) {
		return fmt.Errorf("month key must use YYYY-MM format, got %q", monthKey)
	}

	_, err := s.db.ExecContext(ctx,
		`INSERT INTO credit_ledger (provider, endpoint, credits_used, month_key, created_at) VALUES (?, ?, ?, ?, ?)`,
		provider, endpoint, credits, monthKey, formatTime(s.nowUTC()),
	)
	if err != nil {
		return fmt.Errorf("recording credit usage: %w", err)
	}
	return nil
}

// CreditsUsed sums credits spent with provider in monthKey.
func (s *Store) CreditsUsed(ctx context.Context, provider, monthKey string) (int, error) {
	var used int64
	err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(credits_used), 0) FROM credit_ledger WHERE provider = ? AND month_key = ?`,
		strings.TrimSpace(provider), strings.TrimSpace(monthKey),
	).Scan(&used)
	if err != nil {
		return 0, fmt.Errorf("summing credit usage: %w", err)
	}
	return int(used), nil
}

func validMonthKey(value string) bool {
	if len(value) != 7 {
		return false
	}
	_, err := time.Parse("2006-01", value)
	return err == nil
}

// UpsertModelCooldown persists the latest quota headers or cooldown state for
// a model. ResetAt, when non-empty, must be RFC3339.
func (s *Store) UpsertModelCooldown(ctx context.Context, cooldown ModelCooldown) error {
	cooldown.ModelID = strings.TrimSpace(cooldown.ModelID)
	if cooldown.ModelID == "" {
		return errors.New("model_id is required")
	}
	if cooldown.RemainingTokens < 0 {
		return fmt.Errorf("remaining_tokens must be non-negative, got %d", cooldown.RemainingTokens)
	}
	if cooldown.RemainingRequests < 0 {
		return fmt.Errorf("remaining_requests must be non-negative, got %d", cooldown.RemainingRequests)
	}

	resetAt := strings.TrimSpace(cooldown.ResetAt)
	if resetAt != "" {
		parsed, err := time.Parse(time.RFC3339Nano, resetAt)
		if err != nil {
			return fmt.Errorf("reset_at must be RFC3339, got %q: %w", resetAt, err)
		}
		resetAt = formatTime(parsed)
	}

	_, err := s.db.ExecContext(ctx, `
INSERT INTO model_cooldowns (model_id, remaining_tokens, remaining_requests, reset_at, last_error, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (model_id) DO UPDATE SET
    remaining_tokens = excluded.remaining_tokens,
    remaining_requests = excluded.remaining_requests,
    reset_at = excluded.reset_at,
    last_error = excluded.last_error,
    updated_at = excluded.updated_at`,
		cooldown.ModelID, cooldown.RemainingTokens, cooldown.RemainingRequests,
		resetAt, cooldown.LastError, formatTime(s.nowUTC()),
	)
	if err != nil {
		return fmt.Errorf("upserting model cooldown %q: %w", cooldown.ModelID, err)
	}
	return nil
}

// GetModelCooldown returns one model's cooldown state. The boolean is false
// when no row exists.
func (s *Store) GetModelCooldown(ctx context.Context, modelID string) (ModelCooldown, bool, error) {
	var c ModelCooldown
	err := s.db.QueryRowContext(ctx, `
SELECT model_id, remaining_tokens, remaining_requests, reset_at, last_error, updated_at
FROM model_cooldowns WHERE model_id = ?`, strings.TrimSpace(modelID),
	).Scan(&c.ModelID, &c.RemainingTokens, &c.RemainingRequests, &c.ResetAt, &c.LastError, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ModelCooldown{}, false, nil
	}
	if err != nil {
		return ModelCooldown{}, false, fmt.Errorf("getting model cooldown %q: %w", modelID, err)
	}
	return c, true, nil
}

// ListModelCooldowns returns all persisted model cooldowns ordered by model_id.
func (s *Store) ListModelCooldowns(ctx context.Context) ([]ModelCooldown, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT model_id, remaining_tokens, remaining_requests, reset_at, last_error, updated_at
FROM model_cooldowns ORDER BY model_id`)
	if err != nil {
		return nil, fmt.Errorf("listing model cooldowns: %w", err)
	}
	defer rows.Close()

	cooldowns := make([]ModelCooldown, 0)
	for rows.Next() {
		var c ModelCooldown
		if err := rows.Scan(&c.ModelID, &c.RemainingTokens, &c.RemainingRequests, &c.ResetAt, &c.LastError, &c.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scanning model cooldown: %w", err)
		}
		cooldowns = append(cooldowns, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating model cooldowns: %w", err)
	}
	return cooldowns, nil
}

// AddPitch logs a pitch script against an existing lead.
func (s *Store) AddPitch(ctx context.Context, pitch Pitch) (int64, error) {
	pitch.Channel = strings.TrimSpace(pitch.Channel)
	pitch.ScriptText = strings.TrimSpace(pitch.ScriptText)
	pitch.DeepLink = strings.TrimSpace(pitch.DeepLink)

	if pitch.LeadID <= 0 {
		return 0, fmt.Errorf("lead_id must be positive, got %d", pitch.LeadID)
	}
	switch pitch.Channel {
	case "whatsapp", "ig", "email":
	default:
		return 0, fmt.Errorf("invalid pitch channel %q", pitch.Channel)
	}
	if pitch.ScriptText == "" {
		return 0, errors.New("pitch script_text is required")
	}

	result, err := s.db.ExecContext(ctx, `
INSERT INTO pitches (lead_id, channel, script_text, deep_link, created_at)
VALUES (?, ?, ?, ?, ?)`,
		pitch.LeadID, pitch.Channel, pitch.ScriptText, pitch.DeepLink, formatTime(s.nowUTC()),
	)
	if err != nil {
		return 0, fmt.Errorf("recording pitch for lead %d: %w", pitch.LeadID, err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("reading pitch id: %w", err)
	}
	return id, nil
}
