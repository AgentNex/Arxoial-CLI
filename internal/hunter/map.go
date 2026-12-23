package hunter

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/arxoial/arxoial/internal/store"
)

type mapLead struct {
	Name      string  `json:"name"`
	City      string  `json:"city"`
	Phone     string  `json:"phone"`
	Instagram string  `json:"instagram"`
	Website   string  `json:"website"`
	Lat       float64 `json:"lat"`
	Lng       float64 `json:"lng"`
}

type mapData struct {
	StyleURL string    `json:"styleUrl"`
	Leads    []mapLead `json:"leads"`
}

var mapHTMLTemplate = template.Must(template.New("leads_map").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>arx hunted leads map</title>
  <link rel="stylesheet" href="https://unpkg.com/maplibre-gl@5.6.0/dist/maplibre-gl.css">
  <style>
    html, body { margin: 0; height: 100%; font-family: ui-sans-serif, system-ui, -apple-system, sans-serif; background: #faf8f5; color: #1c1917; }
    #map { position: absolute; inset: 0; }
    .arx-panel { position: absolute; z-index: 2; top: 12px; left: 12px; max-width: min(340px, calc(100% - 48px)); padding: 12px 14px; border-radius: 14px; background: rgba(255,255,255,0.92); box-shadow: 0 8px 30px rgba(28,25,23,0.14); backdrop-filter: blur(10px); }
    .arx-panel h1 { margin: 0 0 4px; font-size: 15px; letter-spacing: -0.01em; }
    .arx-panel p { margin: 0; font-size: 12px; color: #57534e; }
    .arx-popup { font-size: 12px; line-height: 1.45; color: #1c1917; min-width: 160px; }
    .arx-popup strong { display: block; font-size: 13px; margin-bottom: 2px; }
    .arx-popup a { color: #1d4ed8; word-break: break-all; }
  </style>
</head>
<body>
  <div id="map" role="application" aria-label="Map of hunted leads"></div>
  <div class="arx-panel">
    <h1>arxoial hunted leads</h1>
    <p id="lead-count">Plotting leads...</p>
  </div>
  <script id="leads-data" type="application/json">{{.}}</script>
  <script src="https://unpkg.com/maplibre-gl@5.6.0/dist/maplibre-gl.js"></script>
  <script>
    (function () {
      const data = JSON.parse(document.getElementById('leads-data').textContent || '{}');
      const leads = Array.isArray(data.leads) ? data.leads : [];
      const countEl = document.getElementById('lead-count');
      countEl.textContent = leads.length + ' lead' + (leads.length === 1 ? '' : 's') + ' with map pins';
      const fallbackStyle = {
        version: 8,
        sources: {
          osm: {
            type: 'raster',
            tiles: ['https://tile.openstreetmap.org/{z}/{x}/{y}.png'],
            tileSize: 256,
            attribution: '&copy; OpenStreetMap contributors'
          }
        },
        layers: [{ id: 'osm', type: 'raster', source: 'osm' }]
      };
      const center = leads.length ? [leads[0].lng, leads[0].lat] : [78.9629, 20.5937];
      const map = new maplibregl.Map({
        container: 'map',
        style: data.styleUrl || fallbackStyle,
        center: center,
        zoom: leads.length ? 12 : 4,
        attributionControl: true
      });
      map.addControl(new maplibregl.NavigationControl(), 'top-right');
      if (!leads.length) return;
      const bounds = new maplibregl.LngLatBounds();
      leads.forEach(function (lead) {
        const popup = document.createElement('div');
        popup.className = 'arx-popup';
        const title = document.createElement('strong');
        title.textContent = lead.name;
        popup.appendChild(title);
        const meta = document.createElement('div');
        meta.textContent = [lead.city, lead.phone, lead.instagram].filter(Boolean).join(' · ');
        popup.appendChild(meta);
        if (lead.website) {
          const link = document.createElement('a');
          link.href = lead.website;
          link.target = '_blank';
          link.rel = 'noopener noreferrer';
          link.textContent = lead.website;
          popup.appendChild(link);
        }
        const marker = new maplibregl.Marker({ color: '#1d4ed8' })
          .setLngLat([lead.lng, lead.lat])
          .setPopup(new maplibregl.Popup({ offset: 24 }).setDOMContent(popup))
          .addTo(map);
        bounds.extend([lead.lng, lead.lat]);
        if (leads.length === 1) marker.togglePopup();
      });
      map.fitBounds(bounds, { padding: 48, maxZoom: 15 });
    })();
  </script>
</body>
</html>
`))

// WriteMapFile writes a standalone MapLibre GL JS HTML map plotting the leads
// that have coordinates. When mapTilerKey is present, the MapTiler streets
// style is used; otherwise the map falls back to OpenStreetMap raster tiles.
func WriteMapFile(path string, leads []store.Lead, mapTilerKey string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("map output path is required")
	}

	pins := make([]mapLead, 0, len(leads))
	for _, lead := range leads {
		if lead.Lat == nil || lead.Lng == nil {
			continue
		}
		pins = append(pins, mapLead{
			Name:      lead.Name,
			City:      lead.City,
			Phone:     lead.Phone,
			Instagram: lead.Instagram,
			Website:   lead.Website,
			Lat:       *lead.Lat,
			Lng:       *lead.Lng,
		})
	}

	styleURL := ""
	if key := strings.TrimSpace(mapTilerKey); key != "" {
		styleURL = "https://api.maptiler.com/maps/streets-v2/style.json?key=" + url.QueryEscape(key)
	}
	payload, err := json.Marshal(mapData{StyleURL: styleURL, Leads: pins})
	if err != nil {
		return fmt.Errorf("encoding map data: %w", err)
	}
	// encoding/json already escapes <, > and & as \u003c, \u003e, \u0026.
	// Keep this defensive replacement so script content can never terminate
	// the surrounding script element.
	encoded := strings.ReplaceAll(string(payload), "</", `<\/`)
	encoded = strings.ReplaceAll(encoded, "<!--", `<\!--`)

	var builder strings.Builder
	if err := mapHTMLTemplate.Execute(&builder, encoded); err != nil {
		return fmt.Errorf("rendering map HTML: %w", err)
	}

	if dir := filepath.Dir(path); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("creating map output directory %s: %w", dir, err)
		}
	}
	if err := os.WriteFile(path, []byte(builder.String()), 0o644); err != nil {
		return fmt.Errorf("writing map file %s: %w", path, err)
	}
	return nil
}
