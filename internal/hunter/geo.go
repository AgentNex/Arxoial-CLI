package hunter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/arxoial/arxoial/internal/store"
)

const maxResponseBytes = 8 << 20

// GeoOptions configures the MapTiler + Overpass geo-hunter.
type GeoOptions struct {
	APIKey      string
	BaseURL     string
	OverpassURL string
	Store       *store.Store
	HTTPClient  *http.Client
}

// GeoHunter converts a city/neighbourhood query into a bounding box and finds
// matching local businesses in OpenStreetMap.
type GeoHunter struct {
	apiKey      string
	baseURL     string
	overpassURL string
	store       *store.Store
	client      *http.Client
}

// GeoRequest describes one local-business hunt.
type GeoRequest struct {
	Arena int
	City  string
	Niche string
	Limit int
}

// NewGeoHunter builds a GeoHunter. The API key is required; the store is
// required only when Hunt is called.
func NewGeoHunter(opts GeoOptions) (*GeoHunter, error) {
	apiKey := strings.TrimSpace(opts.APIKey)
	if apiKey == "" {
		return nil, errors.New("maptiler api key is required")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultMapTilerBaseURL
	}
	overpassURL := strings.TrimSpace(opts.OverpassURL)
	if overpassURL == "" {
		overpassURL = DefaultOverpassEndpoint
	}
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &GeoHunter{
		apiKey:      apiKey,
		baseURL:     baseURL,
		overpassURL: overpassURL,
		store:       opts.Store,
		client:      client,
	}, nil
}

// Geocode resolves a place query to a [south, west, north, east] bounding box.
func (h *GeoHunter) Geocode(ctx context.Context, query string) (BBox, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return BBox{}, errors.New("geocoding query is required")
	}

	endpoint := h.baseURL + "/geocoding/" + url.PathEscape(query) + ".json"
	u, err := url.Parse(endpoint)
	if err != nil {
		return BBox{}, fmt.Errorf("building maptiler geocoding URL: %w", err)
	}
	q := u.Query()
	q.Set("key", h.apiKey)
	q.Set("country", "in")
	q.Set("limit", "1")
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return BBox{}, fmt.Errorf("building maptiler geocoding request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "arxoial/0.2 (+https://github.com/AgentNex/Arxoial-CLI)")

	resp, err := h.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return BBox{}, fmt.Errorf("maptiler geocoding: %w", ctx.Err())
		}
		return BBox{}, fmt.Errorf("maptiler geocoding request failed: %s", redactSecret(err.Error(), h.apiKey))
	}
	defer func() { _ = resp.Body.Close() }()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if readErr != nil {
		return BBox{}, fmt.Errorf("reading maptiler geocoding response: %w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 200 {
			snippet = snippet[:200]
		}
		if snippet != "" {
			return BBox{}, fmt.Errorf("maptiler geocoding failed: http %d: %s", resp.StatusCode, snippet)
		}
		return BBox{}, fmt.Errorf("maptiler geocoding failed: http %d", resp.StatusCode)
	}

	var featureCollection struct {
		Features []struct {
			BBox []float64 `json:"bbox"`
		} `json:"features"`
	}
	if err := json.Unmarshal(body, &featureCollection); err != nil {
		return BBox{}, fmt.Errorf("decoding maptiler geocoding response: %w", err)
	}
	if len(featureCollection.Features) == 0 {
		return BBox{}, fmt.Errorf("maptiler geocoding returned no geocoding results for %q", query)
	}
	rawBBox := featureCollection.Features[0].BBox
	if len(rawBBox) != 4 {
		return BBox{}, fmt.Errorf("maptiler geocoding feature missing bbox for %q", query)
	}
	for _, value := range rawBBox {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return BBox{}, fmt.Errorf("maptiler geocoding returned non-finite bbox for %q", query)
		}
	}
	bbox := BBox{
		South: rawBBox[1],
		West:  rawBBox[0],
		North: rawBBox[3],
		East:  rawBBox[2],
	}
	if bbox.South >= bbox.North || bbox.West >= bbox.East {
		return BBox{}, fmt.Errorf("maptiler geocoding returned invalid bbox for %q", query)
	}
	return bbox, nil
}

// BuildOverpassQuery builds the Overpass QL query for local business tags
// inside bbox. The bbox values are in Overpass' [south, west, north, east]
// order.
func BuildOverpassQuery(bbox BBox) string {
	filter := "(" + bbox.String() + ")"
	lines := []string{
		"[out:json][timeout:25];",
		"(",
		`  nwr["shop"]` + filter + ";",
		`  nwr["amenity"]` + filter + ";",
		`  nwr["craft"]` + filter + ";",
		`  nwr["beauty"]` + filter + ";",
		`  nwr["tattoo"]` + filter + ";",
		`  nwr["cafe"]` + filter + ";",
		`  nwr["studio"]` + filter + ";",
		");",
		"out center;",
	}
	return strings.Join(lines, "\n")
}

type osmElement struct {
	Type   string   `json:"type"`
	ID     int64    `json:"id"`
	Lat    *float64 `json:"lat,omitempty"`
	Lon    *float64 `json:"lon,omitempty"`
	Center *struct {
		Lat float64 `json:"lat"`
		Lon float64 `json:"lon"`
	} `json:"center,omitempty"`
	Tags map[string]string `json:"tags"`
}

type osmResponse struct {
	Elements []osmElement `json:"elements"`
	Remark   string       `json:"remark"`
}

func (h *GeoHunter) fetchOverpass(ctx context.Context, bbox BBox) ([]osmElement, error) {
	form := url.Values{}
	form.Set("data", BuildOverpassQuery(bbox))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.overpassURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("building overpass request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "arxoial/0.2 (+https://github.com/AgentNex/Arxoial-CLI)")

	resp, err := h.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("overpass query: %w", ctx.Err())
		}
		return nil, fmt.Errorf("overpass request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if readErr != nil {
		return nil, fmt.Errorf("reading overpass response: %w", readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 200 {
			snippet = snippet[:200]
		}
		if snippet != "" {
			return nil, fmt.Errorf("overpass query failed: http %d: %s", resp.StatusCode, snippet)
		}
		return nil, fmt.Errorf("overpass query failed: http %d", resp.StatusCode)
	}

	var parsed osmResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decoding overpass response: %w", err)
	}
	if parsed.Remark != "" && len(parsed.Elements) == 0 {
		return nil, fmt.Errorf("overpass query returned remark: %s", parsed.Remark)
	}
	return parsed.Elements, nil
}

type geoCandidate struct {
	lead  store.Lead
	flags huntFlags
	order int
}

// Hunt geocodes req.City, queries Overpass, prioritizes contactable leads and
// missing-website opportunities, and upserts the selected leads as HUNTED.
func (h *GeoHunter) Hunt(ctx context.Context, req GeoRequest) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	arena, city, niche, limit, err := normalizeHuntRequest(req.Arena, req.City, req.Niche, req.Limit, 0)
	if err != nil {
		return Result{}, err
	}
	if h.store == nil {
		return Result{}, errors.New("store is required for geo hunting")
	}

	bbox, err := h.Geocode(ctx, city)
	if err != nil {
		return Result{}, err
	}
	elements, err := h.fetchOverpass(ctx, bbox)
	if err != nil {
		return Result{}, err
	}

	seen := make(map[string]struct{}, len(elements))
	candidates := make([]geoCandidate, 0, len(elements))
	deduplicated := 0
	for _, element := range elements {
		if element.Tags == nil {
			continue
		}
		name := strings.TrimSpace(element.Tags["name"])
		if name == "" {
			continue
		}

		osmKey := ""
		if element.Type != "" && element.ID != 0 {
			osmKey = "osm:" + element.Type + ":" + idString(element.ID)
		}
		if osmKey != "" {
			if _, exists := seen[osmKey]; exists {
				deduplicated++
				continue
			}
			seen[osmKey] = struct{}{}
		}

		var latPtr, lngPtr *float64
		if element.Lat != nil && element.Lon != nil {
			lat, lng := *element.Lat, *element.Lon
			latPtr, lngPtr = &lat, &lng
		} else if element.Center != nil {
			lat, lng := element.Center.Lat, element.Center.Lon
			latPtr, lngPtr = &lat, &lng
		}

		phoneRaw := firstNonEmpty(element.Tags["phone"], element.Tags["contact:phone"], element.Tags["contact:mobile"], element.Tags["mobile"])
		whatsappRaw := firstNonEmpty(element.Tags["contact:whatsapp"], element.Tags["whatsapp"])
		phone := phoneRaw
		if phone == "" && whatsappRaw != "" {
			phone = parseWhatsappPhone(whatsappRaw)
		}
		instagramRaw := firstNonEmpty(element.Tags["contact:instagram"], element.Tags["instagram"])
		instagram := normalizeInstagram(instagramRaw)
		email := firstNonEmpty(element.Tags["email"], element.Tags["contact:email"])
		website := normalizeWebsite(firstNonEmpty(element.Tags["website"], element.Tags["contact:website"], element.Tags["url"]))

		contactPriority := phone != "" || instagramRaw != "" || whatsappRaw != ""
		flags := huntFlags{
			WebsiteMissing:  website == "",
			ContactPriority: contactPriority,
			HasPhone:        phoneRaw != "",
			HasInstagram:    instagramRaw != "",
			HasWhatsapp:     whatsappRaw != "",
			OSMType:         element.Type,
			OSMID:           idString(element.ID),
		}
		lead := store.Lead{
			Arena:        arena,
			Niche:        niche,
			Name:         name,
			City:         city,
			Phone:        phone,
			Instagram:    instagram,
			Email:        email,
			Website:      website,
			Lat:          latPtr,
			Lng:          lngPtr,
			Source:       "geo",
			PrecheckJSON: marshalFlags(flags),
			Status:       store.StatusHunted,
		}
		candidates = append(candidates, geoCandidate{lead: lead, flags: flags, order: len(candidates)})
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		left, right := candidates[i], candidates[j]
		if left.flags.ContactPriority != right.flags.ContactPriority {
			return left.flags.ContactPriority
		}
		if left.flags.WebsiteMissing != right.flags.WebsiteMissing {
			return left.flags.WebsiteMissing
		}
		return left.order < right.order
	})
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}

	leads := make([]store.Lead, 0, len(candidates))
	for _, candidate := range candidates {
		stored, err := h.store.UpsertLead(ctx, candidate.lead)
		if err != nil {
			return Result{}, fmt.Errorf("persisting geo lead %q: %w", candidate.lead.Name, err)
		}
		leads = append(leads, stored)
	}

	return Result{
		Arena:        arena,
		Source:       "geo",
		City:         city,
		Niche:        niche,
		Limit:        limit,
		Count:        len(leads),
		Deduplicated: deduplicated,
		CreditsUsed:  0,
		BBox:         &bbox,
		Leads:        leads,
	}, nil
}
