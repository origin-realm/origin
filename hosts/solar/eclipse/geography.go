package eclipse

import (
	_ "embed"
	"encoding/json"
)

// Public-domain Natural Earth 1:50m shapes, reduced to the two land corridors
// near this forecast. These only label already-computed coordinates.
//
//go:embed data/path-countries.json
var countriesJSON []byte

type landPass struct {
	Country string `json:"iso3"`
	First   string `json:"first_sample_utc"`
	Last    string `json:"last_sample_utc"`
}

type ring [][2]float64

func (boundary ring) contains(lon, lat float64) bool {
	inside := false
	for i, a := range boundary {
		b := boundary[(i+1)%len(boundary)]
		if (a[1] > lat) != (b[1] > lat) && lon < a[0]+(b[0]-a[0])*(lat-a[1])/(b[1]-a[1]) {
			inside = !inside
		}
	}
	return inside
}

func labelLand(points []pathPoint) ([]landPass, error) {
	var countries []struct {
		Code     string   `json:"iso3"`
		Polygons [][]ring `json:"polygons"`
	}
	if err := json.Unmarshal(countriesJSON, &countries); err != nil {
		return nil, err
	}
	locate := func(p pathPoint) string {
		for _, country := range countries {
			for _, polygon := range country.Polygons {
				inside := false
				for _, boundary := range polygon {
					if boundary.contains(p.Lon, p.Lat) {
						inside = !inside
					}
				}
				if inside {
					return country.Code
				}
			}
		}
		return ""
	}
	var land []landPass
	previous := ""
	for _, p := range points {
		name := locate(p)
		if name != "" {
			if name != previous {
				land = append(land, landPass{name, p.UTC, p.UTC})
			} else {
				land[len(land)-1].Last = p.UTC
			}
		}
		previous = name
	}
	return land, nil
}
