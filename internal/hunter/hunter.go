// Package hunter implements arxoial's pluggable lead-hunting sources:
// MapTiler + OpenStreetMap Overpass for local businesses, and Context.dev
// Web Search for Indian digital prospects.
package hunter

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/arxoial/arxoial/internal/store"
)

const (
	// DefaultMapTilerBaseURL is the MapTiler Cloud API base URL.
	DefaultMapTilerBaseURL = "https://api.maptiler.com"
	// DefaultOverpassEndpoint is the default OpenStreetMap Overpass interpreter.
	DefaultOverpassEndpoint = "https://overpass.private.coffee/api/interpreter"
	// DefaultContextDevBaseURL is the Context.dev API base URL.
	DefaultContextDevBaseURL = "https://api.context.dev/v1"
	// ContextDevSearchEndpoint is the endpoint label recorded in credit_ledger.
	ContextDevSearchEndpoint = "POST /v1/search"
	// DefaultLimit is used when a hunt request omits a positive limit.
	DefaultLimit = 25
	// DefaultMonthlyCreditCap leaves headroom under the 1,000 free credits.
	DefaultMonthlyCreditCap = 950
	// MaxWebLimit is the maximum results accepted by Context.dev Web Search.
	MaxWebLimit = 100
)

// ErrBudgetExceeded is returned when a Context.dev call would exceed the
// configured monthly credit cap. No HTTP call is made in that case.
var ErrBudgetExceeded = errors.New("context.dev monthly credit budget exceeded")

// BudgetExceededError describes a rejected Context.dev call.
type BudgetExceededError struct {
	MonthKey  string
	Used      int
	Cap       int
	Requested int
}

// Error implements error.
func (e *BudgetExceededError) Error() string {
	return fmt.Sprintf("context.dev monthly credit budget exceeded for %s: %d/%d credits used, request needs %d", e.MonthKey, e.Used, e.Cap, e.Requested)
}

// Unwrap makes errors.Is(err, ErrBudgetExceeded) work.
func (e *BudgetExceededError) Unwrap() error { return ErrBudgetExceeded }

// BBox is an Overpass bounding box in [south, west, north, east] order.
type BBox struct {
	South float64
	West  float64
	North float64
	East  float64
}

// Array returns the bbox as [south, west, north, east].
func (b BBox) Array() [4]float64 {
	return [4]float64{b.South, b.West, b.North, b.East}
}

// String formats the bbox for an Overpass QL filter.
func (b BBox) String() string {
	return fmt.Sprintf("%.6f,%.6f,%.6f,%.6f", b.South, b.West, b.North, b.East)
}

// MarshalJSON encodes the bbox as a JSON array [south, west, north, east].
func (b BBox) MarshalJSON() ([]byte, error) {
	return json.Marshal(b.Array())
}

// UnmarshalJSON decodes a JSON array [south, west, north, east].
func (b *BBox) UnmarshalJSON(data []byte) error {
	var arr [4]float64
	if err := json.Unmarshal(data, &arr); err != nil {
		return fmt.Errorf("bbox must be an array of four numbers: %w", err)
	}
	b.South, b.West, b.North, b.East = arr[0], arr[1], arr[2], arr[3]
	return nil
}

// Result is the deterministic result of one hunt. Leads are persisted with
// status HUNTED and include their SQLite IDs.
type Result struct {
	Arena            int          `json:"arena"`
	Source           string       `json:"source"`
	City             string       `json:"city"`
	Niche            string       `json:"niche"`
	Limit            int          `json:"limit"`
	Count            int          `json:"count"`
	Deduplicated     int          `json:"deduplicated"`
	CreditsUsed      int          `json:"credits_used"`
	CreditsRemaining int          `json:"credits_remaining,omitempty"`
	CreditCap        int          `json:"credit_cap,omitempty"`
	BBox             *BBox        `json:"bbox,omitempty"`
	Leads            []store.Lead `json:"leads"`
}

// huntFlags is stored in leads.precheck_json so downstream phases can act on
// hunt-time signals without spending credits.
type huntFlags struct {
	WebsiteMissing  bool   `json:"website_missing"`
	ContactPriority bool   `json:"contact_priority"`
	HasPhone        bool   `json:"has_phone"`
	HasInstagram    bool   `json:"has_instagram"`
	HasWhatsapp     bool   `json:"has_whatsapp"`
	OSMType         string `json:"osm_type,omitempty"`
	OSMID           string `json:"osm_id,omitempty"`
	SourceURL       string `json:"source_url,omitempty"`
	Snippet         string `json:"snippet,omitempty"`
}

func marshalFlags(flags huntFlags) string {
	data, err := json.Marshal(flags)
	if err != nil {
		return "{}"
	}
	return string(data)
}

func validateArena(arena int) error {
	if arena < 1 || arena > 4 {
		return fmt.Errorf("arena must be between 1 and 4, got %d", arena)
	}
	return nil
}

func normalizeHuntRequest(arena int, city, niche string, limit, maxLimit int) (int, string, string, int, error) {
	if err := validateArena(arena); err != nil {
		return 0, "", "", 0, err
	}
	city = strings.TrimSpace(city)
	niche = strings.TrimSpace(niche)
	if city == "" {
		return 0, "", "", 0, errors.New("city is required")
	}
	if niche == "" {
		return 0, "", "", 0, errors.New("niche is required")
	}
	if limit < 0 {
		return 0, "", "", 0, fmt.Errorf("limit must be positive, got %d", limit)
	}
	if limit == 0 {
		limit = DefaultLimit
	}
	if maxLimit > 0 && limit > maxLimit {
		return 0, "", "", 0, fmt.Errorf("limit must be between 1 and %d, got %d", maxLimit, limit)
	}
	return arena, city, niche, limit, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func normalizeWebsite(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	} else if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	return u.String()
}

func normalizeDedupeURL(raw string) string {
	normalized := normalizeWebsite(raw)
	if normalized == "" {
		return ""
	}
	u, err := url.Parse(normalized)
	if err != nil || u.Host == "" {
		return strings.ToLower(strings.TrimRight(strings.TrimSpace(raw), "/"))
	}
	host := strings.ToLower(u.Host)
	host = strings.TrimPrefix(host, "www.")
	if host == "" {
		host = strings.ToLower(u.Host)
	}
	path := strings.TrimRight(u.Path, "/")
	query := u.Query()
	for key := range query {
		if strings.HasPrefix(strings.ToLower(key), "utm_") {
			query.Del(key)
		}
	}
	encodedQuery := query.Encode()
	if encodedQuery != "" {
		return u.Scheme + "://" + host + path + "?" + encodedQuery
	}
	return u.Scheme + "://" + host + path
}

func normalizeInstagram(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	candidate := raw
	if !strings.Contains(candidate, "://") {
		lower := strings.ToLower(candidate)
		if strings.Contains(lower, "instagram.com/") || strings.HasPrefix(lower, "www.instagram.com") {
			candidate = "https://" + strings.TrimPrefix(candidate, "//")
		}
	}
	if strings.Contains(candidate, "://") {
		u, err := url.Parse(candidate)
		if err == nil && strings.Contains(strings.ToLower(u.Host), "instagram.com") {
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(parts) > 0 {
				handle := strings.TrimSpace(strings.TrimPrefix(parts[0], "@"))
				if handle != "" {
					return "@" + handle
				}
			}
		}
	}
	return raw
}

func parseWhatsappPhone(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	if strings.Contains(lower, "wa.me/") || strings.Contains(lower, "whatsapp.com/") {
		candidate := raw
		if !strings.Contains(candidate, "://") {
			candidate = "https://" + candidate
		}
		if u, err := url.Parse(candidate); err == nil {
			host := strings.ToLower(u.Host)
			switch {
			case strings.Contains(host, "wa.me"):
				parts := strings.Split(strings.Trim(u.Path, "/"), "/")
				if len(parts) > 0 && strings.TrimSpace(parts[0]) != "" {
					return "+" + strings.TrimPrefix(strings.TrimSpace(parts[0]), "+")
				}
			case strings.Contains(host, "whatsapp.com"):
				if phone := strings.TrimSpace(u.Query().Get("phone")); phone != "" {
					return "+" + strings.TrimPrefix(phone, "+")
				}
			}
		}
	}
	return raw
}

func cleanSearchTitle(title, rawURL string) string {
	title = strings.TrimSpace(title)
	for _, marker := range []string{
		" • Instagram",
		" | Instagram",
		" - Instagram",
		" | Linktree",
		" - Linktree",
		" | LinkedIn",
		" - LinkedIn",
		" | Facebook",
		" - Facebook",
	} {
		if idx := strings.Index(title, marker); idx > 0 {
			title = strings.TrimSpace(title[:idx])
			break
		}
	}
	if title != "" {
		for _, sep := range []string{" | ", " — ", " – ", " - "} {
			if idx := strings.Index(title, sep); idx > 0 {
				if prefix := strings.TrimSpace(title[:idx]); prefix != "" {
					title = prefix
					break
				}
			}
		}
	}
	if title != "" {
		return title
	}
	if u, err := url.Parse(normalizeWebsite(rawURL)); err == nil && u.Host != "" {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		for i := len(parts) - 1; i >= 0; i-- {
			if part := strings.TrimSpace(parts[i]); part != "" {
				return part
			}
		}
		return strings.TrimPrefix(strings.ToLower(u.Host), "www.")
	}
	return strings.TrimSpace(rawURL)
}

func domainFromURL(raw string) string {
	u, err := url.Parse(normalizeWebsite(raw))
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}

func isInstagramURL(raw string) bool {
	u, err := url.Parse(normalizeWebsite(raw))
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(u.Hostname()), "instagram.com")
}

func redactSecret(message, secret string) string {
	if secret == "" {
		return message
	}
	return strings.ReplaceAll(message, secret, "[REDACTED]")
}

func idString(id int64) string {
	return strconv.FormatInt(id, 10)
}
