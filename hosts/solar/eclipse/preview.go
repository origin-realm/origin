package eclipse

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/origin-realm/origin/hosts/solar/orbit"
)

const (
	previewStart       = "2026-01-01"
	previewEnd         = "2027-06-30"
	previewTAIMinusUTC = 37
)

type previewMetadata struct {
	Date        string  `json:"date"`
	Status      string  `json:"status"`
	EclipseType string  `json:"event_eclipse_type"`
	TAIMinusUTC int     `json:"tai_minus_utc_s"`
	DUT1        float64 `json:"ut1_minus_utc_s"`
	DUT1Next    float64 `json:"next_ut1_minus_utc_s"`
	EOPSource   string  `json:"eop_source"`
}

type previewCollection struct {
	Type string `json:"type"`
	previewMetadata
	Features []previewFeature `json:"features"`
}

type previewFeature struct {
	Type       string       `json:"type"`
	Geometry   previewPoint `json:"geometry"`
	Properties any          `json:"properties"`
}

type previewPoint struct {
	Type        string     `json:"type"`
	Coordinates [2]float64 `json:"coordinates"`
}

type previewSiteProperties struct {
	previewMetadata
	Kind string `json:"kind"`
	Site
	Visibility   string `json:"visibility"`
	VisibleStart string `json:"visible_start_utc,omitempty"`
	VisibleEnd   string `json:"visible_end_utc,omitempty"`
	C1           string `json:"c1_utc,omitempty"`
	C2           string `json:"c2_utc,omitempty"`
	Maximum      string `json:"maximum_utc,omitempty"`
	C3           string `json:"c3_utc,omitempty"`
	C4           string `json:"c4_utc,omitempty"`
}

type previewPathProperties struct {
	previewMetadata
	Kind      string  `json:"kind"`
	UTC       string  `json:"utc"`
	UT1       string  `json:"ut1"`
	Magnitude float64 `json:"magnitude"`
}

// PreviewGeoJSON calculates an unsealed central-eclipse preview for a UTC date
// between 2026-01-01 and 2027-06-30. dut1 and dut1Next are caller-
// supplied UT1−UTC seconds at 00:00 UTC on that date and the next date. It uses
// a constant TAI−UTC of 37 seconds and does not search for non-central eclipses.
func PreviewGeoJSON(date string, dut1, dut1Next float64, sites []Site) ([]byte, error) {
	parsed, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return nil, fmt.Errorf("date must be YYYY-MM-DD: %w", err)
	}
	if date < previewStart || date > previewEnd {
		return nil, fmt.Errorf("date must be between %s and %s (inclusive)", previewStart, previewEnd)
	}
	if !previewInRange(dut1, -0.9, 0.9) || !previewInRange(dut1Next, -0.9, 0.9) {
		return nil, errors.New("DUT1 at both UTC midnights must be finite and between -0.9 and 0.9 seconds")
	}
	if len(sites) == 0 {
		return nil, errors.New("at least one site is required")
	}
	ids := make(map[string]bool, len(sites))
	for _, site := range sites {
		if site.ID == "" || strings.TrimSpace(site.ID) != site.ID || !utf8.ValidString(site.ID) {
			return nil, fmt.Errorf("site ID must be nonempty UTF-8 without surrounding whitespace: %q", site.ID)
		}
		if ids[site.ID] {
			return nil, fmt.Errorf("duplicate site ID %q", site.ID)
		}
		ids[site.ID] = true
		if strings.TrimSpace(site.Name) == "" || !utf8.ValidString(site.Name) {
			return nil, fmt.Errorf("site %q requires a nonempty UTF-8 name", site.ID)
		}
		if !previewInRange(site.Lat, -90, 90) || !previewInRange(site.Lon, -180, 180) ||
			!previewInRange(site.Elevation, -500, 10000) {
			return nil, fmt.Errorf("site %q requires finite latitude [-90,90], longitude [-180,180] and elevation [-500,10000] m", site.ID)
		}
	}

	target := dayIndex(parsed)
	direction := 1
	if target < 0 {
		direction = -1
	}
	state := orbit.Initial()
	for day := 0; day != target; day += direction {
		state, err = stepDay(state, direction)
		if err != nil {
			return nil, fmt.Errorf("advance orbit to %s: %w", dayDate(day+direction).Format(time.DateOnly), err)
		}
	}
	rot := rotation{TAIMinusUTC: previewTAIMinusUTC, DUT1: dut1, DUT1Next: dut1Next, Source: "caller_supplied"}
	eclipse, err := findDay(target, state, rot)
	if err != nil {
		return nil, fmt.Errorf("search the orbit for %s: %w", date, err)
	}
	if eclipse == nil {
		return nil, fmt.Errorf("no central eclipse found on %s; non-central eclipses are not evaluated", date)
	}
	result := eclipse.summarize(sites, true)
	var eclipseType string
	switch result.Kind {
	case "A":
		eclipseType = "annular"
	case "T":
		eclipseType = "total"
	case "H":
		eclipseType = "hybrid"
	default:
		return nil, fmt.Errorf("unknown model eclipse type %q", result.Kind)
	}
	metadata := previewMetadata{
		Date: result.Date, Status: "unsealed_preview", EclipseType: eclipseType,
		TAIMinusUTC: rot.TAIMinusUTC, DUT1: rot.DUT1, DUT1Next: rot.DUT1Next, EOPSource: rot.Source,
	}
	collection := previewCollection{
		Type: "FeatureCollection", previewMetadata: metadata,
		Features: make([]previewFeature, 0, len(sites)+len(result.CentralPath)+1),
	}
	for _, site := range result.Sites {
		contacts := site.Contacts
		properties := previewSiteProperties{
			previewMetadata: metadata, Kind: "site", Site: site.Site,
			Visibility: site.Visibility, VisibleStart: site.VisibleStart, VisibleEnd: site.VisibleEnd,
			C1: contacts["c1"], C2: contacts["c2"], Maximum: contacts["maximum"],
			C3: contacts["c3"], C4: contacts["c4"],
		}
		collection.Features = append(collection.Features, newPreviewFeature(site.Lon, site.Lat, properties))
	}
	for _, point := range result.CentralPath {
		collection.addPathPoint("centerline_sample", point)
	}
	collection.addPathPoint("greatest", result.Greatest)
	data, err := json.Marshal(collection)
	if err != nil {
		return nil, fmt.Errorf("encode preview GeoJSON: %w", err)
	}
	return append(data, '\n'), nil
}

func previewInRange(value, low, high float64) bool {
	// Both comparisons are false for NaN; infinities fall outside the range.
	return low <= value && value <= high
}

func newPreviewFeature(lon, lat float64, properties any) previewFeature {
	return previewFeature{
		Type:       "Feature",
		Geometry:   previewPoint{Type: "Point", Coordinates: [2]float64{lon, lat}},
		Properties: properties,
	}
}

func (collection *previewCollection) addPathPoint(kind string, point pathPoint) {
	properties := previewPathProperties{
		previewMetadata: collection.previewMetadata, Kind: kind,
		UTC: point.UTC, UT1: strings.TrimSuffix(point.UT1, "Z"), Magnitude: point.Magnitude,
	}
	collection.Features = append(collection.Features, newPreviewFeature(point.Lon, point.Lat, properties))
}
