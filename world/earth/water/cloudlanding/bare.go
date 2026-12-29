package cloudlanding

import (
	"fmt"
	"math"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

type BarePosting struct {
	ReceiptID string
	Phases
	Extra bool
}

type BareReceipt struct {
	BarePosting
	Accepted bool
}

type BareApplication struct {
	Before   water.DryStateV3
	Applied  water.DrySettledV3
	Runoff   runoff.RunoffInput
	Postings []BarePosting
	Reasons  []string
}

type BareResult struct {
	Confirmation
	Application BareApplication
	Receipts    []BareReceipt
}

type BarePlan struct {
	offer       Offer
	application BareApplication
	origin      runoff.RunoffOrigin
	routable    bool
}

// QuoteBare tests a true opening dry stock after original E. Already-liquid
// cloud rain can enter its real soil room; excess needs the actual same-area
// bare terrain intake. A known intake may hold water without a sea outlet.
// Already-solid cloud enters snow with zero extra cold. This seam gives no
// condensation heat and cannot melt, conduct heat, or advance the day.
func QuoteBare(o Offer, cell int, geometry model.Cell, opening water.DryStateV3, terrain ShelfTerrain) (BarePlan, error) {
	if !o.valid() || cell != o.Cell || geometry.BareLandAreaM2() != o.AreaM2 || opening.SoilLiquidKg < 0 || opening.Snow.Kg < 0 {
		return BarePlan{}, fmt.Errorf("cloud landing: mismatching original bare support or old stock")
	}
	p := BarePlan{offer: o, application: BareApplication{Before: opening},
		origin: runoff.RunoffOrigin{CellID: cell, Surface: runoff.BareLandSurface, IceSupportID: -1}}
	if terrain != nil {
		area, ok := terrain.SourceAreaM2(p.origin)
		p.routable = ok && area == o.AreaM2
	}
	due := o.allowable()
	paid := Phases{LiquidKg: min(due.LiquidKg, math.MaxInt64-opening.SoilLiquidKg), IceKg: min(due.IceKg, math.MaxInt64-opening.Snow.Kg)}
	if paid != due {
		p.application.Reasons = append(p.application.Reasons, "bare stock cannot represent the whole offered parcel")
	}
	applied, err := stageBare(o.AreaM2, opening, paid)
	if err != nil {
		return BarePlan{}, err
	}
	if applied.RunoffKg > 0 && !p.routable {
		// This water could not be accepted by a proved terrain input; only
		// the receiver's actual soil room survives this offer.
		paid.LiquidKg -= applied.RunoffKg
		applied, err = stageBare(o.AreaM2, opening, paid)
		if err != nil {
			return BarePlan{}, err
		}
		p.application.Reasons = append(p.application.Reasons, "bare soil full and no same-source terrain input for overflow")
	}
	p.application.Applied = applied
	p.application.Runoff = p.runoff(applied.RunoffKg)
	r, s := min(o.Request.LiquidKg, paid.LiquidKg), min(o.Request.IceKg, paid.IceKg)
	for _, group := range []struct {
		label  string
		amount Phases
		extra  bool
	}{{"rain/request", Phases{LiquidKg: r}, false}, {"snow/request", Phases{IceKg: s}, false},
		{"rain/extra", Phases{LiquidKg: paid.LiquidKg - r}, true}, {"snow/extra", Phases{IceKg: paid.IceKg - s}, true}} {
		if group.amount != (Phases{}) {
			p.application.Postings = append(p.application.Postings, BarePosting{
				ReceiptID: o.id() + "/bare/" + group.label, Phases: group.amount, Extra: group.extra})
		}
	}
	return p, nil
}

func stageBare(area int64, opening water.DryStateV3, paid Phases) (water.DrySettledV3, error) {
	return water.SettleDryV3(area, opening, paid.LiquidKg, 0, water.IceSupportParcel{Kg: paid.IceKg},
		water.IceSupportParcel{}, 0, model.WideJ{}, model.WideJ{})
}

func (p BarePlan) runoff(kg int64) runoff.RunoffInput {
	if kg == 0 {
		return runoff.RunoffInput{}
	}
	return runoff.RunoffInput{From: p.origin, Parcel: runoff.Liquid{Kg: kg}}
}

func (p BarePlan) Application() BareApplication {
	a := p.application
	a.Postings = slices.Clone(a.Postings)
	a.Reasons = slices.Clone(a.Reasons)
	return a
}

// ConfirmBare compares the material actually consumed by the native bare
// receiver before ordinary P/melt and its actual local terrain input. A
// rejected part is still cloud. This is not a second soil/weather step.
func (p BarePlan) ConfirmBare(cut, schedule string, consumed water.DrySettledV3, terrainIn runoff.RunoffInput, receipts []BareReceipt) (BareResult, error) {
	if !p.offer.valid() || cut != p.offer.OpeningCut || schedule != p.offer.ScheduleID || len(receipts) != len(p.application.Postings) {
		return BareResult{}, fmt.Errorf("cloud landing: unrelated or incomplete bare receiving acknowledgment")
	}
	actual := make(map[string]BareReceipt, len(receipts))
	for _, receipt := range receipts {
		if _, seen := actual[receipt.ReceiptID]; seen {
			return BareResult{}, fmt.Errorf("cloud landing: duplicate bare receiving receipt")
		}
		actual[receipt.ReceiptID] = receipt
	}
	out := BareResult{Application: BareApplication{Before: p.application.Before, Reasons: slices.Clone(p.application.Reasons)}}
	paid := Phases{}
	for _, post := range p.application.Postings {
		r, found := actual[post.ReceiptID]
		if !found || r.BarePosting != post {
			return BareResult{}, fmt.Errorf("cloud landing: changed actual bare receiving receipt")
		}
		out.Receipts = append(out.Receipts, r)
		if r.Accepted {
			paid.LiquidKg += post.LiquidKg
			paid.IceKg += post.IceKg
			out.Application.Postings = append(out.Application.Postings, post)
		} else {
			out.Application.Reasons = append(out.Application.Reasons, "same-cut bare receiving parcel was refused")
		}
	}
	want, err := stageBare(p.offer.AreaM2, p.application.Before, paid)
	if err != nil {
		return BareResult{}, err
	}
	if consumed != want || terrainIn != p.runoff(want.RunoffKg) || want.RunoffKg > 0 && !p.routable {
		return BareResult{}, fmt.Errorf("cloud landing: actual bare stock or supported 0 C terrain intake did not receive the exact material")
	}
	out.Application.Applied, out.Application.Runoff = consumed, terrainIn
	out.Confirmation, err = p.offer.confirmation(paid)
	return out, err
}
