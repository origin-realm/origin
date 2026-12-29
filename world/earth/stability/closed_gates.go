package stability

import (
	"encoding/hex"
	"math/big"
	"strings"
)

func (o *Observer) annualChecksExact(year yearRecord) []Check {
	checks := o.annualChecks(year)
	n := len(o.layout.Cells)
	for i := range checks {
		c := &checks[i]
		cell := c.Row*o.layout.Cols + c.Col
		switch {
		case c.Name == "annual.net-radiation":
			area := int64(0)
			for _, g := range o.layout.Cells {
				area += g.AreaM2
			}
			c.Passed = powerWithin(&year.netRadiation, area)
		case strings.HasPrefix(c.Name, "annual.fulfillment."):
			component := 0
			if strings.HasSuffix(c.Name, "snow") {
				component = 2
			}
			if strings.HasSuffix(c.Name, "positive-evaporation") {
				component = 4
			}
			req, paid := new(big.Int), new(big.Int)
			for j := 0; j < n; j++ {
				req.Add(req, year.requests[component][j].integer())
				paid.Add(paid, year.requests[component+1][j].integer())
				if c.Name == "annual.fulfillment.total-precipitation" {
					req.Add(req, year.requests[2][j].integer())
					paid.Add(paid, year.requests[3][j].integer())
				}
			}
			c.RequestedKg, c.PaidKg = req.String(), paid.String()
			if req.Sign() > 0 {
				fraction := new(big.Rat).SetFrac(paid, req)
				c.FractionExact = fraction.RatString()
				c.Value, _ = fraction.Float64()
			} else {
				c.FractionExact = "no-request"
			}
			c.Passed = new(big.Int).Mul(new(big.Int).Set(paid), big.NewInt(2)).Cmp(req) >= 0
		case c.Name == "annual.wet-cell-fulfillment":
			req := new(big.Int).Add(year.requests[0][cell].integer(), year.requests[2][cell].integer())
			paid := new(big.Int).Add(year.requests[1][cell].integer(), year.requests[3][cell].integer())
			c.Passed = new(big.Int).Mul(paid, big.NewInt(10)).Cmp(req) >= 0
		case c.Name == "annual.wet-month-coverage":
			wet, fulfilled := 0, 0
			for month, length := range monthLengths {
				req := year.precipRequests[0][month*n+cell].integer()
				paid := year.precipRequests[1][month*n+cell].integer()
				threshold := new(big.Int).Mul(big.NewInt(o.layout.Cells[cell].AreaM2), big.NewInt(int64(length)))
				if req.Cmp(threshold) >= 0 {
					wet++
					if new(big.Int).Mul(paid, big.NewInt(10)).Cmp(req) >= 0 {
						fulfilled++
					}
				}
			}
			c.Passed = wet > 0 && fulfilled*2 >= wet
		case c.Name == "annual.wet-tropical-flora-stock":
			left := new(big.Int).Mul(year.rawAnnual[10*n+cell].integer(), big.NewInt(10))
			right := new(big.Int).Mul(big.NewInt(o.initialLiveRaw[cell]), big.NewInt(365))
			c.Passed = left.Cmp(right) >= 0
		case c.Name == "annual.wet-tropical-flora-assimilation":
			c.Passed = year.assimilationRaw[cell].integer().Sign() > 0
		case strings.HasPrefix(c.Name, "annual.seasonal-cycle."):
			h := 0
			if strings.HasSuffix(c.Name, "south") {
				h = 1
			}
			warm := new(big.Rat).SetFrac(year.warmRaw[h].integer(), big.NewInt(year.warmAreaDays[h]))
			cold := new(big.Rat).SetFrac(year.coldRaw[h].integer(), big.NewInt(year.coldAreaDays[h]))
			difference := new(big.Rat).Sub(warm, cold)
			c.Passed = difference.Cmp(big.NewRat(1000, 1)) >= 0
		}
	}
	return checks
}

func powerWithin(joules *big.Int, area int64) bool {
	left := new(big.Int).Mul(new(big.Int).Abs(new(big.Int).Set(joules)), big.NewInt(10))
	right := new(big.Int).Mul(big.NewInt(area), big.NewInt(31536000))
	return left.Cmp(right) <= 0
}

func validHex(value string, length int) bool {
	if len(value) != length {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded)*2 == length
}

func (o *Observer) checkFullDomain() {
	valid := o.layout.Rows == 36 && o.layout.Cols == 72 && len(o.layout.Cells) == 2592
	var area int64
	var north, south, tropicalOcean, tropicalWetLand, land, ice, landIce, shelfIce int64
	for i, c := range o.layout.Cells {
		valid = valid && c.LatitudeMilliDeg == int32(-87500+5000*c.Row)
		area += c.AreaM2
		land += c.BareLandAreaM2()
		ice += c.IceSurfaceAreaM2()
		landIce += c.LandAreaM2() - c.BareLandAreaM2()
		shelfIce += c.NonLandIceM2
		if c.LatitudeMilliDeg >= 30000 && c.LatitudeMilliDeg <= 60000 {
			north += c.AreaM2
		}
		if c.LatitudeMilliDeg <= -30000 && c.LatitudeMilliDeg >= -60000 {
			south += c.AreaM2
		}
		if abs32(c.LatitudeMilliDeg) <= 20000 {
			tropicalOcean += c.OceanAreaM2() - c.NonLandIceM2
			if o.wet[i] {
				tropicalWetLand += c.BareLandAreaM2()
			}
		}
	}
	valid = valid && area == 510064471906560 && north > 0 && south > 0 && tropicalOcean > 0 && tropicalWetLand > 0 && land > 0 && ice > 0 && landIce > 0 && shelfIce > 0 && validHex(o.config.SourceSHA256, 64) && o.config.WorldHash != "" && validHex(o.config.ProgramRevision, 40)
	value := 0.0
	if !valid {
		value = 1
	}
	put(o.hard, Check{Name: "domain.real-five-degree-globe", Unit: "violations", Scope: "fixed-domain", Value: value, Relation: "equal", Passed: valid, Detail: "36x72 real row centers and fixed source area; both midlatitude hemispheres, tropical open sea, preselected wet tropical bare land and all physical surface domains required"})
	if o.config.VerifyFixedGeometry == nil {
		o.unavailable["independently decoded fixed joint source masks"] = true
	} else if err := o.config.VerifyFixedGeometry(FixedGeometryBinding{
		SourceSHA256: o.config.SourceSHA256, WorldHash: o.config.WorldHash, ProgramRevision: o.config.ProgramRevision, Grid: o.layout,
	}); err != nil {
		o.unavailable["independently decoded fixed joint source masks"] = true
		put(o.hard, Check{Name: "domain.fixed-source-binding", Unit: "violations", Scope: "fixed-domain", Value: 1, Relation: "equal", Passed: false, Detail: err.Error()})
	}
}
