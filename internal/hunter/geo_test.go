package hunter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arxoial/arxoial/internal/store"
)

func newTestStore(t *testing.T) *store.Store {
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

func intPtr(v int) *int { return &v }

func decodePrecheck(t *testing.T, raw string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("precheck_json %q is not valid JSON: %v", raw, err)
	}
	return out
}

func TestGeoHunter_GeocodeAndHunt(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)

	var (
		geocodePath  string
		geocodeQuery url.Values
		overpassBody url.Values
		overpassUA   string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/geocoding/"):
			geocodePath = r.URL.Path
			geocodeQuery = r.URL.Query()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"type": "FeatureCollection",
				"features": [
					{
						"type": "Feature",
						"bbox": [73.98, 15.58, 74.02, 15.62],
						"center": [74.0, 15.6],
						"place_name": "Assagao, Goa, India"
					}
				]
			}`)
		case r.URL.Path == "/api/interpreter":
			if r.Method != http.MethodPost {
				t.Errorf("Overpass method = %s, want POST", r.Method)
			}
			if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
				t.Errorf("Overpass Content-Type = %q, want form-urlencoded", ct)
			}
			overpassUA = r.Header.Get("User-Agent")
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("reading overpass body: %v", err)
			}
			values, err := url.ParseQuery(string(body))
			if err != nil {
				t.Errorf("parsing overpass form: %v", err)
			}
			overpassBody = values
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"elements": [
					{
						"type": "node", "id": 101, "lat": 15.601, "lon": 73.991,
						"tags": {"name": "Ink Tattoo Studio", "shop": "tattoo", "phone": "+91 98765 43210"}
					},
					{
						"type": "way", "id": 202, "center": {"lat": 15.602, "lon": 73.992},
						"tags": {"name": "Goa Cafe", "amenity": "cafe", "website": "https://goacafe.example", "contact:instagram": "@goacafe"}
					},
					{
						"type": "node", "id": 303, "lat": 15.603, "lon": 73.993,
						"tags": {"name": "Quiet Studio", "shop": "studio", "contact:whatsapp": "+91 90000 00000"}
					},
					{
						"type": "node", "id": 404, "lat": 15.604, "lon": 73.994,
						"tags": {"name": "No Contact Salon", "shop": "beauty"}
					},
					{
						"type": "node", "id": 505, "lat": 15.605, "lon": 73.995,
						"tags": {"shop": "beauty"}
					},
					{
						"type": "node", "id": 606, "lat": 15.606, "lon": 73.996,
						"tags": {"name": "Wa Only Studio", "contact:whatsapp": "https://wa.me/919876543210", "shop": "beauty"}
					}
				]
			}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	gh, err := NewGeoHunter(GeoOptions{
		APIKey:      "map_test",
		BaseURL:     server.URL,
		OverpassURL: server.URL + "/api/interpreter",
		Store:       st,
	})
	if err != nil {
		t.Fatalf("NewGeoHunter() error = %v", err)
	}

	bbox, err := gh.Geocode(context.Background(), "Assagao, Goa")
	if err != nil {
		t.Fatalf("Geocode() error = %v", err)
	}
	if bbox.South != 15.58 || bbox.West != 73.98 || bbox.North != 15.62 || bbox.East != 74.02 {
		t.Errorf("BBox = %+v, want south=15.58 west=73.98 north=15.62 east=74.02", bbox)
	}
	if bbox.Array() != [4]float64{15.58, 73.98, 15.62, 74.02} {
		t.Errorf("BBox.Array() = %v, want [15.58 73.98 15.62 74.02]", bbox.Array())
	}
	if bbox.String() != "15.580000,73.980000,15.620000,74.020000" {
		t.Errorf("BBox.String() = %q", bbox.String())
	}
	if geocodePath != "/geocoding/Assagao, Goa.json" {
		t.Errorf("geocode path = %q, want /geocoding/Assagao, Goa.json", geocodePath)
	}
	if geocodeQuery.Get("key") != "map_test" || geocodeQuery.Get("country") != "in" {
		t.Errorf("geocode query = %v, want key=map_test country=in", geocodeQuery)
	}

	result, err := gh.Hunt(context.Background(), GeoRequest{
		Arena: 1,
		City:  "Assagao, Goa",
		Niche: "tattoo",
		Limit: 5,
	})
	if err != nil {
		t.Fatalf("Hunt() error = %v", err)
	}
	if result.Source != "geo" || result.Arena != 1 || result.City != "Assagao, Goa" || result.Niche != "tattoo" {
		t.Errorf("result metadata = %+v", result)
	}
	if result.Count != 5 || len(result.Leads) != 5 {
		t.Fatalf("Count/Leads = %d/%d, want 5/5", result.Count, len(result.Leads))
	}
	if result.Deduplicated != 0 {
		t.Errorf("Deduplicated = %d, want 0", result.Deduplicated)
	}
	if result.CreditsUsed != 0 {
		t.Errorf("CreditsUsed = %d, want 0", result.CreditsUsed)
	}
	if result.BBox == nil {
		t.Fatal("Result.BBox = nil, want bbox")
	}
	if *result.BBox != bbox {
		t.Errorf("Result.BBox = %+v, want %+v", *result.BBox, bbox)
	}

	if overpassBody == nil {
		t.Fatal("Overpass was not called")
	}
	ql := overpassBody.Get("data")
	for _, want := range []string{
		"15.580000,73.980000,15.620000,74.020000",
		`nwr["shop"]`,
		`nwr["amenity"]`,
		`nwr["craft"]`,
		`nwr["beauty"]`,
		`nwr["tattoo"]`,
		`nwr["cafe"]`,
		`nwr["studio"]`,
		"out center;",
	} {
		if !strings.Contains(ql, want) {
			t.Errorf("Overpass QL missing %q:\n%s", want, ql)
		}
	}
	if !strings.Contains(overpassUA, "arxoial") {
		t.Errorf("Overpass User-Agent = %q, want arxoial identifier", overpassUA)
	}

	// Contactable leads must sort ahead of the plain no-contact lead.
	lastName := result.Leads[len(result.Leads)-1].Name
	if lastName != "No Contact Salon" {
		t.Errorf("last lead = %q, want No Contact Salon (contact leads prioritized first)", lastName)
	}

	byName := make(map[string]store.Lead, len(result.Leads))
	for _, lead := range result.Leads {
		byName[lead.Name] = lead
		if lead.Status != store.StatusHunted {
			t.Errorf("%s status = %q, want HUNTED", lead.Name, lead.Status)
		}
		if lead.Arena != 1 || lead.City != "Assagao, Goa" || lead.Niche != "tattoo" || lead.Source != "geo" {
			t.Errorf("%s metadata = %+v", lead.Name, lead)
		}
		if lead.ID <= 0 {
			t.Errorf("%s ID = %d, want persisted id", lead.Name, lead.ID)
		}
	}

	ink := byName["Ink Tattoo Studio"]
	if ink.Phone != "+91 98765 43210" {
		t.Errorf("Ink phone = %q", ink.Phone)
	}
	if ink.Website != "" {
		t.Errorf("Ink website = %q, want empty", ink.Website)
	}
	if ink.Lat == nil || *ink.Lat != 15.601 || ink.Lng == nil || *ink.Lng != 73.991 {
		t.Errorf("Ink coordinates = %v,%v, want 15.601,73.991", ink.Lat, ink.Lng)
	}
	flags := decodePrecheck(t, ink.PrecheckJSON)
	if flags["website_missing"] != true || flags["contact_priority"] != true || flags["has_phone"] != true {
		t.Errorf("Ink precheck flags = %v", flags)
	}

	cafe := byName["Goa Cafe"]
	if cafe.Website != "https://goacafe.example" || cafe.Instagram != "@goacafe" {
		t.Errorf("Goa Cafe website/instagram = %q/%q", cafe.Website, cafe.Instagram)
	}
	if cafe.Lat == nil || *cafe.Lat != 15.602 || cafe.Lng == nil || *cafe.Lng != 73.992 {
		t.Errorf("Goa Cafe center coordinates = %v,%v", cafe.Lat, cafe.Lng)
	}
	cafeFlags := decodePrecheck(t, cafe.PrecheckJSON)
	if cafeFlags["website_missing"] != false || cafeFlags["contact_priority"] != true || cafeFlags["has_instagram"] != true {
		t.Errorf("Goa Cafe precheck flags = %v", cafeFlags)
	}

	waOnly := byName["Wa Only Studio"]
	if waOnly.Phone != "+919876543210" {
		t.Errorf("Wa Only phone = %q, want parsed wa.me phone +919876543210", waOnly.Phone)
	}
	waFlags := decodePrecheck(t, waOnly.PrecheckJSON)
	if waFlags["has_whatsapp"] != true || waFlags["contact_priority"] != true {
		t.Errorf("Wa Only precheck flags = %v", waFlags)
	}

	// Re-hunting the same data must not create duplicate SQLite rows.
	again, err := gh.Hunt(context.Background(), GeoRequest{Arena: 1, City: "Assagao, Goa", Niche: "tattoo", Limit: 10})
	if err != nil {
		t.Fatalf("second Hunt() error = %v", err)
	}
	if again.Count != 5 {
		t.Errorf("second Hunt Count = %d, want 5", again.Count)
	}
	counts, err := st.CountLeadsByStatus(context.Background())
	if err != nil {
		t.Fatalf("CountLeadsByStatus() error = %v", err)
	}
	if counts[store.StatusHunted] != 5 {
		t.Errorf("stored HUNTED leads = %d, want 5 (SQLite dedupe)", counts[store.StatusHunted])
	}
}

func TestGeoHunter_LimitKeepsHighestPriorityLeads(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/geocoding/") {
			_, _ = io.WriteString(w, `{"features":[{"bbox":[73.0,15.0,74.0,16.0]}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"elements":[
			{"type":"node","id":1,"lat":15.1,"lon":73.1,"tags":{"name":"Plain One","shop":"cafe"}},
			{"type":"node","id":2,"lat":15.2,"lon":73.2,"tags":{"name":"Plain Two","shop":"cafe","website":"https://two.example"}},
			{"type":"node","id":3,"lat":15.3,"lon":73.3,"tags":{"name":"Contact Lead","shop":"cafe","contact:instagram":"@contact"}},
			{"type":"node","id":4,"lat":15.4,"lon":73.4,"tags":{"name":"Website Only","shop":"cafe","website":"https://web.example"}}
		]}`)
	}))
	defer server.Close()

	gh, err := NewGeoHunter(GeoOptions{APIKey: "k", BaseURL: server.URL, OverpassURL: server.URL + "/api/interpreter", Store: st})
	if err != nil {
		t.Fatal(err)
	}
	result, err := gh.Hunt(context.Background(), GeoRequest{Arena: 2, City: "Bandra West, Mumbai", Niche: "cafe", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if result.Count != 2 {
		t.Fatalf("Count = %d, want 2", result.Count)
	}
	if result.Leads[0].Name != "Contact Lead" {
		t.Errorf("first lead = %q, want Contact Lead", result.Leads[0].Name)
	}
	// Among equal-priority non-contact leads, the one missing a website is a
	// better opportunity and sorts first.
	if result.Leads[1].Name != "Plain One" {
		t.Errorf("second lead = %q, want Plain One (website missing)", result.Leads[1].Name)
	}
}

func TestGeoHunter_BatchDeduplication(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/geocoding/") {
			_, _ = io.WriteString(w, `{"features":[{"bbox":[73.0,15.0,74.0,16.0]}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"elements":[
			{"type":"node","id":10,"lat":15.1,"lon":73.1,"tags":{"name":"Duplicate Studio","shop":"tattoo","phone":"111"}},
			{"type":"node","id":10,"lat":15.1,"lon":73.1,"tags":{"name":"Duplicate Studio","shop":"tattoo","phone":"111"}},
			{"type":"node","id":10,"lat":15.1,"lon":73.1,"tags":{"name":"Duplicate Studio Renamed","shop":"tattoo","phone":"111"}},
			{"type":"node","id":11,"lat":15.2,"lon":73.2,"tags":{"name":"Second Studio","shop":"tattoo","phone":"222"}}
		]}`)
	}))
	defer server.Close()

	gh, err := NewGeoHunter(GeoOptions{APIKey: "k", BaseURL: server.URL, OverpassURL: server.URL + "/api/interpreter", Store: st})
	if err != nil {
		t.Fatal(err)
	}
	result, err := gh.Hunt(context.Background(), GeoRequest{Arena: 1, City: "Goa", Niche: "tattoo", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if result.Count != 2 {
		t.Errorf("Count = %d, want 2 unique leads", result.Count)
	}
	if result.Deduplicated != 2 {
		t.Errorf("Deduplicated = %d, want 2", result.Deduplicated)
	}
}

func TestGeoHunter_GeocodeErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{name: "no features", status: 200, body: `{"features":[]}`, wantErr: "no geocoding results"},
		{name: "missing bbox", status: 200, body: `{"features":[{"center":[73,15]}]}`, wantErr: "bbox"},
		{name: "invalid json", status: 200, body: `{bad`, wantErr: "decoding"},
		{name: "forbidden", status: 403, body: `{"message":"invalid key"}`, wantErr: "403"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer server.Close()
			gh, err := NewGeoHunter(GeoOptions{APIKey: "k", BaseURL: server.URL})
			if err != nil {
				t.Fatal(err)
			}
			_, err = gh.Geocode(context.Background(), "Goa")
			if err == nil {
				t.Fatal("Geocode() error = nil, want error")
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tt.wantErr)) {
				t.Errorf("Geocode() error = %q, want mention %q", err, tt.wantErr)
			}
		})
	}
}

func TestGeoHunter_OverpassError(t *testing.T) {
	t.Parallel()
	st := newTestStore(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/geocoding/") {
			_, _ = io.WriteString(w, `{"features":[{"bbox":[73.0,15.0,74.0,16.0]}]}`)
			return
		}
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, "upstream down")
	}))
	defer server.Close()
	gh, err := NewGeoHunter(GeoOptions{APIKey: "k", BaseURL: server.URL, OverpassURL: server.URL + "/api/interpreter", Store: st})
	if err != nil {
		t.Fatal(err)
	}
	_, err = gh.Hunt(context.Background(), GeoRequest{Arena: 1, City: "Goa", Niche: "tattoo"})
	if err == nil {
		t.Fatal("Hunt() error = nil, want Overpass error")
	}
	if !strings.Contains(err.Error(), "502") {
		t.Errorf("error = %q, want status 502", err)
	}
}

func TestGeoHunter_Validation(t *testing.T) {
	t.Parallel()
	if _, err := NewGeoHunter(GeoOptions{}); err == nil {
		t.Error("NewGeoHunter() without API key error = nil, want error")
	}
	st := newTestStore(t)
	gh, err := NewGeoHunter(GeoOptions{APIKey: "k", BaseURL: "http://127.0.0.1:1", OverpassURL: "http://127.0.0.1:1/api"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gh.Hunt(context.Background(), GeoRequest{Arena: 1, City: "Goa", Niche: "tattoo"}); err == nil {
		t.Error("Hunt() without store error = nil, want error")
	}

	gh, err = NewGeoHunter(GeoOptions{APIKey: "k", BaseURL: "http://127.0.0.1:1", OverpassURL: "http://127.0.0.1:1/api", Store: st})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gh.Hunt(context.Background(), GeoRequest{Arena: 1, City: "", Niche: "tattoo"}); err == nil {
		t.Error("Hunt() without city error = nil, want error")
	}
	if _, err := gh.Hunt(context.Background(), GeoRequest{Arena: 5, City: "Goa", Niche: "tattoo"}); err == nil {
		t.Error("Hunt() with arena 5 error = nil, want error")
	}
}

func TestGeoHunter_ContextCancelled(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()
	gh, err := NewGeoHunter(GeoOptions{APIKey: "k", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = gh.Geocode(ctx, "Goa")
	if err == nil {
		t.Fatal("Geocode() error = nil, want cancellation error")
	}
	if !errors.Is(err, context.Canceled) && !strings.Contains(err.Error(), "context canceled") {
		t.Errorf("error = %v, want context canceled", err)
	}
}

func TestBBoxJSONMarshalsSouthWestNorthEast(t *testing.T) {
	t.Parallel()
	data, err := json.Marshal(BBox{South: 15.58, West: 73.98, North: 15.62, East: 74.02})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "[15.58,73.98,15.62,74.02]" {
		t.Errorf("bbox JSON = %s, want [15.58,73.98,15.62,74.02]", data)
	}
}

func TestBBoxStringUsesSixDecimals(t *testing.T) {
	t.Parallel()
	b := BBox{South: 1.2, West: 2.3, North: 3.4, East: 4.5}
	if got := b.String(); got != "1.200000,2.300000,3.400000,4.500000" {
		t.Errorf("String() = %q", got)
	}
}
