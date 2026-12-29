package stability

import "github.com/origin-realm/origin/chronos"

type ClimateMonth struct {
	Month            int      `json:"month"`
	AirK             float64  `json:"air_k"`
	BareLandK        *float64 `json:"bare_land_k"`
	SeaMixedLayerK   *float64 `json:"sea_mixed_layer_k"`
	FixedIceSurfaceK *float64 `json:"fixed_ice_surface_k"`
	DynamicSeaIcePPM *float64 `json:"dynamic_sea_ice_cover_ppm"`
}

type ClimateCell struct {
	Row                   int            `json:"row"`
	Col                   int            `json:"col"`
	LatitudeMilliDeg      int32          `json:"latitude_millideg"`
	LongitudeMilliDegEast int32          `json:"longitude_millideg_east"`
	AreaM2                int64          `json:"area_m2"`
	BareLandM2            int64          `json:"bare_land_m2"`
	OceanMixedLayerM2     int64          `json:"ocean_mixed_layer_m2"`
	OpenSeaM2             int64          `json:"open_sea_m2"`
	FixedLandIceM2        int64          `json:"fixed_land_ice_m2"`
	FixedNonLandIceM2     int64          `json:"fixed_nonland_ice_m2"`
	RawLandPPM            int32          `json:"raw_land_ppm"`
	RawIcePPM             int32          `json:"raw_ice_ppm"`
	JointKnown            bool           `json:"joint_known"`
	Months                []ClimateMonth `json:"months"`
}

type Climatology struct {
	Schema            string               `json:"schema"`
	Status            string               `json:"status"`
	RunID             string               `json:"run_id"`
	WorldHash         string               `json:"world_hash"`
	SourceSHA256      string               `json:"source_sha256"`
	ProgramRevision   string               `json:"program_revision"`
	Scenario          string               `json:"scenario"`
	FirstYear         int                  `json:"first_year"`
	LastYear          int                  `json:"last_year"`
	FirstDay          int                  `json:"first_day"`
	LastDay           int                  `json:"last_day"`
	Rows              int                  `json:"rows"`
	Cols              int                  `json:"cols"`
	AsOfCommittedDay  int                  `json:"as_of_committed_day"`
	NativeHead        chronos.PrefixAnchor `json:"native_head"`
	WindowStartAnchor chronos.PrefixAnchor `json:"window_start_anchor"`
	WindowEndAnchor   chronos.PrefixAnchor `json:"window_end_anchor"`
	EvidenceSHA256    string               `json:"evidence_sha256"`
	Cells             []ClimateCell        `json:"cells"`
	Unavailable       []string             `json:"unavailable"`
}

// Climatology returns the last five COMPLETE years' monthly cell means from
// the same observation stream. Scenario identities and masks are independent;
// it imposes no LGM/PI source-identity or geometry equality requirement.
func (o *Observer) Climatology() Climatology {
	result := Climatology{Schema: "origin.earth.climatology/1", Status: "incomplete", RunID: o.config.RunID, WorldHash: o.config.WorldHash,
		SourceSHA256: o.config.SourceSHA256, ProgramRevision: o.config.ProgramRevision, Scenario: o.config.Scenario,
		Rows: o.layout.Rows, Cols: o.layout.Cols, AsOfCommittedDay: o.lastDay, NativeHead: o.lastAnchor, EvidenceSHA256: o.proofDigest}
	if len(o.years) < 5 {
		return result
	}
	years := o.years[len(o.years)-5:]
	result.FirstYear, result.LastYear = years[0].year, years[4].year
	result.FirstDay, result.LastDay = (result.FirstYear-1)*365+1, result.LastYear*365
	result.WindowStartAnchor, result.WindowEndAnchor = years[0].startAnchor, years[4].endAnchor
	result.Status = "complete"
	if o.config.WorldHash == "" {
		result.Unavailable = append(result.Unavailable, "native world identity")
	}
	if o.config.ProgramRevision == "" {
		result.Unavailable = append(result.Unavailable, "program revision")
	}
	if o.unavailable["actual open-sea dynamic ice cover fractions"] {
		result.Unavailable = append(result.Unavailable, "dynamic sea ice cover")
	}
	if len(result.Unavailable) > 0 {
		result.Status = "incomplete"
	}
	n, width := len(o.layout.Cells), len(o.metrics)*len(o.layout.Cells)
	for index, cell := range o.layout.Cells {
		geometry := ClimateCell{Row: cell.Row, Col: cell.Col, LatitudeMilliDeg: cell.LatitudeMilliDeg,
			LongitudeMilliDegEast: int32(cell.Col)*int32(360000/o.layout.Cols) + int32(180000/o.layout.Cols), AreaM2: cell.AreaM2,
			BareLandM2: cell.BareLandAreaM2(), OceanMixedLayerM2: cell.OceanAreaM2(), OpenSeaM2: cell.OceanAreaM2() - cell.NonLandIceM2,
			FixedLandIceM2: cell.LandAreaM2() - cell.BareLandAreaM2(), FixedNonLandIceM2: cell.NonLandIceM2,
			RawLandPPM: cell.LandPPM, RawIcePPM: cell.IcePPM, JointKnown: cell.JointKnown}
		for month := 0; month < 12; month++ {
			var means [4]float64
			var iceCover float64
			for _, year := range years {
				for pool := range means {
					means[pool] += year.means[month*width+pool*n+index] / 5
				}
				iceCover += year.iceCoverMonthMean[month*n+index] / 5
			}
			row := ClimateMonth{Month: month + 1, AirK: means[0]}
			if cell.BareLandAreaM2() > 0 {
				row.BareLandK = copied(means[1])
			}
			if cell.OceanAreaM2() > 0 {
				row.SeaMixedLayerK = copied(means[2])
			}
			if cell.IceSurfaceAreaM2() > 0 {
				row.FixedIceSurfaceK = copied(means[3])
			}
			if geometry.OpenSeaM2 > 0 && !o.unavailable["actual open-sea dynamic ice cover fractions"] {
				row.DynamicSeaIcePPM = copied(iceCover)
			}
			geometry.Months = append(geometry.Months, row)
		}
		result.Cells = append(result.Cells, geometry)
	}
	return result
}

func copied(value float64) *float64 { return &value }
