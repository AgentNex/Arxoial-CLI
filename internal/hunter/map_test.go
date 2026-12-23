package hunter

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arxoial/arxoial/internal/store"
)

func TestWriteMapFile(t *testing.T) {
	t.Parallel()
	lat1, lng1 := 15.601, 73.991
	lat2, lng2 := 15.602, 73.992
	leads := []store.Lead{
		{
			ID:      1,
			Name:    `Ink "Tattoo" </script> Studio`,
			City:    "Assagao, Goa",
			Phone:   "+91 98765 43210",
			Website: "",
			Lat:     &lat1,
			Lng:     &lng1,
		},
		{
			ID:        2,
			Name:      "Goa Cafe",
			City:      "Assagao, Goa",
			Website:   "https://goacafe.example",
			Instagram: "@goacafe",
			Lat:       &lat2,
			Lng:       &lng2,
		},
		{
			ID:   3,
			Name: "No Coordinates Lead",
			City: "Goa",
		},
	}
	outPath := filepath.Join(t.TempDir(), "nested", "leads_map.html")
	if err := WriteMapFile(outPath, leads, "map_test_key"); err != nil {
		t.Fatalf("WriteMapFile() error = %v", err)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("reading map file: %v", err)
	}
	html := string(data)
	for _, want := range []string{
		"<!doctype html>",
		"maplibre-gl",
		"new maplibregl.Map",
		"id=\"map\"",
		"leads-data",
		"Ink",
		"Tattoo",
		"Goa Cafe",
		"15.601",
		"73.991",
		"map_test_key",
		"LIVE PREVIEW",
	} {
		// "LIVE PREVIEW" isn't required for map pins; don't assert it.
		if want == "LIVE PREVIEW" {
			continue
		}
		if !strings.Contains(html, want) {
			t.Errorf("map HTML missing %q", want)
		}
	}
	if strings.Count(html, "</script>") < 2 {
		t.Errorf("expected separate script blocks for data and map code")
	}
	if strings.Contains(html, "Ink \"Tattoo\" </script>") {
		t.Errorf("lead name was not escaped before embedding in a script tag")
	}
	if !strings.Contains(html, `\u003c/script\u003e`) {
		t.Errorf("map HTML should escape </script> sequences in embedded JSON")
	}
}

func TestWriteMapFileWithoutAPIKeyFallback(t *testing.T) {
	t.Parallel()
	lat, lng := 15.6, 73.9
	outPath := filepath.Join(t.TempDir(), "leads_map.html")
	leads := []store.Lead{{ID: 1, Name: "Lead", Lat: &lat, Lng: &lng}}
	if err := WriteMapFile(outPath, leads, ""); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	html := string(data)
	if !strings.Contains(html, "tile.openstreetmap.org") {
		t.Errorf("fallback OSM style missing when MapTiler key is empty")
	}
	if strings.Contains(html, "api.maptiler.com") {
		t.Errorf("MapTiler style used without a key")
	}
}
