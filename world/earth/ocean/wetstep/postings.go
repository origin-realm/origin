package wetstep

import (
	"fmt"
	"math"
	"math/big"
	"strings"

	"github.com/origin-realm/origin/world/earth/model"
)

type PostingKind string

const (
	Rain              PostingKind = "rain"
	Dew               PostingKind = "dew"
	Snow              PostingKind = "snow"
	Frost             PostingKind = "frost"
	LiquidEvaporation PostingKind = "liquid_evaporation"
	IceSublimation    PostingKind = "ice_sublimation"
	SnowSublimation   PostingKind = "snow_sublimation"
	FloatingSnowMelt  PostingKind = "floating_snow_melt"
	OpenSnowMelt      PostingKind = "open_snow_melt"
	Runoff            PostingKind = "runoff"
	ShelfDrain        PostingKind = "shelf_drain"
	CalvedIceberg     PostingKind = "calved_iceberg"
	HeatOnly          PostingKind = "heat_only"
	PaidPhase         PostingKind = "phase"
)

// Posting is an already paid, source-supported change, not a climate
// request or an evaporation feedback. CounterpartHIntoNodeJ is measured
// relative to 0°C liquid, including -Lf for solid. The host must use this
// same posting to settle the counterpart exactly once.
type Posting struct {
	ReceiptID, SupportEvidenceID string
	SourceSurfaceID              int
	Node                         int
	Kind                         PostingKind
	// Actual exposure from the caller's surface partition, not the whole
	// cell area. Required for snowfall, frost and immediate open-water melt.
	SurfaceSupportM2                                                       int64
	LiquidKg, IceKg, IcebergKg, FloatingSnowKg                             int64
	LiquidSensibleJ, IceSensibleJ, IcebergSensibleJ, FloatingSnowSensibleJ model.WideJ
	// For an immediately melted open-water snowfall only. The host must
	// pair the same solid arrival and the separately funded melt debit.
	IncomingSnowSensibleJ, MeltHeatIntoNodeJ model.WideJ
	CounterpartHIntoNodeJ                    model.WideJ
	LocalRunoffOnly                          bool `json:",omitempty"`
}

// PostingReceipt leaves a rejected parcel at its upstream source.
// The host may debit that source only when Accepted is true.
type PostingReceipt struct {
	Posting
	Accepted bool
	Reason   string
}

func (s *Solver) applyPostings(stocks []NodeStock, posts []Posting, flotation *[]SimpleFlotationReceipt) ([]PostingReceipt, error) {
	receipt := make([]PostingReceipt, len(posts))
	seen := make(map[string]bool, len(posts))
	for i, p := range posts {
		if p.ReceiptID == "" || seen[p.ReceiptID] {
			return nil, fmt.Errorf("wet step: missing or duplicate paid posting identity at %d", i)
		}
		seen[p.ReceiptID] = true
		receipt[i].Posting = p
		if err := validatePosting(p); err != nil {
			return nil, err
		}
		routed := p.Kind == Runoff || p.Kind == ShelfDrain || p.Kind == CalvedIceberg
		if !routed && (p.LocalRunoffOnly || strings.HasPrefix(p.SupportEvidenceID, localRunoffPrefix)) {
			return nil, fmt.Errorf("wet step: local runoff route cannot authorize posting %s of type %q", p.ReceiptID, p.Kind)
		}
		if p.Node < 0 || p.Node >= len(stocks) {
			if routed {
				receipt[i].Reason = "no identified wet destination"
				continue
			}
			return nil, fmt.Errorf("wet step: local posting %s has no wet support", p.ReceiptID)
		}
		n := s.graph.support[p.Node]
		if routed {
			binding, ok := s.routes[p.SupportEvidenceID]
			if !ok || binding.WetNodeID != p.Node || binding.Kind != p.Kind || binding.SourceSurfaceID != p.SourceSurfaceID ||
				binding.LocalRunoffOnly != p.LocalRunoffOnly {
				receipt[i].Reason = "no authorized route into this support"
				continue
			}
		} else if n.Class == UnderFixedShelf && p.Kind != HeatOnly {
			return nil, fmt.Errorf("wet step: atmospheric/phase posting %s targets covered liquid", p.ReceiptID)
		}
		target := &stocks[p.Node]
		before := *target
		if s.icebergDrift != nil && p.Kind == CalvedIceberg && !validColdStock(p.IcebergKg, p.IcebergSensibleJ) {
			return nil, fmt.Errorf("wet step: invalid separately paid iceberg %s", p.ReceiptID)
		}
		if (p.Kind == Snow || p.Kind == Frost || p.Kind == OpenSnowMelt) && (p.SurfaceSupportM2 <= 0 || p.SurfaceSupportM2 > n.AreaM2) {
			return nil, fmt.Errorf("wet step: posting %s has no valid surface exposure", p.ReceiptID)
		}
		if (p.Kind == Snow || p.Kind == Frost) && target.Column.IceKg == 0 {
			receipt[i].Reason = "floating snow needs salt-ice support; upstream solid undelivered"
			continue
		}
		var err error
		for _, part := range []struct {
			mass   *int64
			energy *model.WideJ
			kg     int64
			j      model.WideJ
		}{
			{&target.Column.LiquidKg, &target.Column.LiquidSensibleJ, p.LiquidKg, p.LiquidSensibleJ},
			{&target.Column.IceKg, &target.Column.IceSensibleJ, p.IceKg, p.IceSensibleJ},
			{&target.IcebergKg, &target.IcebergSensibleJ, p.IcebergKg, p.IcebergSensibleJ},
			{&target.FloatingSnowKg, &target.FloatingSnowSensibleJ, p.FloatingSnowKg, p.FloatingSnowSensibleJ},
		} {
			if part.kg < -*part.mass || part.kg > math.MaxInt64-*part.mass {
				return nil, fmt.Errorf("wet step: posting %s exceeds payable material stock", p.ReceiptID)
			}
			*part.mass += part.kg
			if *part.energy, err = model.AddWideJ(*part.energy, part.j); err != nil {
				return nil, err
			}
		}
		if s.icebergDrift != nil && (p.IceKg != 0 || p.LiquidKg != 0 || p.FloatingSnowKg != 0) && target.FloatingSnowKg > simpleDryLimit(n, *target) {
			if err := simpleRebalance(n, p.Node, p.ReceiptID, before, target, flotation); err != nil {
				return nil, err
			}
		}
		if err := validateStock(n, *target); err != nil {
			return nil, fmt.Errorf("wet step: posting %s: %w", p.ReceiptID, err)
		}
		receipt[i].Accepted = true
	}
	return receipt, nil
}

func validatePosting(p Posting) error {
	l, i, b, snow := p.LiquidKg, p.IceKg, p.IcebergKg, p.FloatingSnowKg
	var valid bool
	switch p.Kind {
	case Rain, Dew, Runoff, ShelfDrain:
		valid = l > 0 && i == 0 && b == 0 && snow == 0
	case Snow, Frost:
		valid = snow > 0 && l == 0 && i == 0 && b == 0
	case SnowSublimation:
		valid = snow < 0 && l == 0 && i == 0 && b == 0
	case FloatingSnowMelt:
		valid = l > 0 && l == -snow && i == 0 && b == 0
	case OpenSnowMelt:
		valid = l > 0 && i == 0 && b == 0 && snow == 0 && validColdStock(l, p.IncomingSnowSensibleJ) && p.MeltHeatIntoNodeJ.High >= 0
	case LiquidEvaporation:
		valid = l < 0 && i == 0 && b == 0 && snow == 0
	case IceSublimation:
		valid = i < 0 && l == 0 && b == 0 && snow == 0
	case CalvedIceberg:
		valid = b > 0 && l == 0 && i == 0 && snow == 0
	case HeatOnly:
		valid = l == 0 && i == 0 && b == 0 && snow == 0
	case PaidPhase:
		valid = l != 0 && l != math.MinInt64 && l == -i && b == 0 && snow == 0
	}
	if !valid {
		return fmt.Errorf("wet step: posting %s does not match type %q", p.ReceiptID, p.Kind)
	}
	// Do not use water receipts to slip energy into an unrelated phase.
	if p.Kind != HeatOnly &&
		((l == 0 && p.LiquidSensibleJ != (model.WideJ{})) ||
			(i == 0 && p.IceSensibleJ != (model.WideJ{})) ||
			(b == 0 && p.IcebergSensibleJ != (model.WideJ{})) ||
			(snow == 0 && p.FloatingSnowSensibleJ != (model.WideJ{}))) {
		return fmt.Errorf("wet step: posting %s attaches energy to an unrelated phase", p.ReceiptID)
	}
	if p.Kind == OpenSnowMelt {
		arrival := p.IncomingSnowSensibleJ.BigInt()
		arrival.Sub(arrival, new(big.Int).Mul(big.NewInt(l), big.NewInt(model.FusionJPerKg)))
		arrival.Add(arrival, p.MeltHeatIntoNodeJ.BigInt())
		if arrival.Cmp(p.LiquidSensibleJ.BigInt()) != 0 {
			return fmt.Errorf("wet step: open snowfall %s was not paid to its liquid state", p.ReceiptID)
		}
	} else if p.IncomingSnowSensibleJ != (model.WideJ{}) || p.MeltHeatIntoNodeJ != (model.WideJ{}) {
		return fmt.Errorf("wet step: posting %s spends unrelated open-water melt heat", p.ReceiptID)
	}
	e := p.LiquidSensibleJ.BigInt()
	e.Add(e, p.IceSensibleJ.BigInt())
	e.Add(e, p.IcebergSensibleJ.BigInt())
	e.Add(e, p.FloatingSnowSensibleJ.BigInt())
	solid := totalMass(0, i, b, snow)
	e.Sub(e, solid.Mul(solid, big.NewInt(model.FusionJPerKg)))
	if e.Cmp(p.CounterpartHIntoNodeJ.BigInt()) != 0 {
		return fmt.Errorf("wet step: posting %s counterpart enthalpy does not close", p.ReceiptID)
	}
	return nil
}
