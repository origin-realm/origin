package cloudlanding

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

type ShelfTerrain interface {
	SourceAreaM2(runoff.RunoffOrigin) (int64, bool)
}

type ShelfPosting struct {
	ReceiptID string
	Rain      runoff.RunoffInput // 0 °C water for the real owning terrain, not a wet node below it
	Snow      water.IceSupportParcel
	Extra     bool
}

type ShelfPlan struct {
	offer          Offer
	receiver       fixedIceReceiver
	support        water.IceSupport
	before, staged water.IceSupportStockV3
	posts          []ShelfPosting
	reasons        []string
}

type ShelfApplication struct {
	Before, IceWithActualSnow water.IceSupportStockV3
	Postings                  []ShelfPosting
}

type ShelfReceipt struct {
	ShelfPosting
	Accepted bool
}

type ShelfResult struct {
	Confirmation
	Application ShelfApplication
	Receipts    []ShelfReceipt
	Reasons     []string
}

type fixedIceReceiver struct {
	kind    water.IceSupportKind
	surface runoff.TerrainSurface
	name    string
	stage   func(water.IceSupport, water.IceSupportStockV3, int64) (water.IceSupportStockV3, error)
}

// QuoteShelf plans the receiving snow addition and shelf-top terrain rain.
// A valid shelf top may keep water locally even if its downstream ocean
// outlet rejects it. Atmospheric rain must not target the ocean underneath.
// The host runs its one ordinary ice-support step on these confirmed inputs,
// retaining the same day/SMB/old-snow fields through this phase-preserving seam.
func QuoteShelf(o Offer, support water.IceSupport, opening water.IceSupportStockV3, terrain ShelfTerrain) (ShelfPlan, error) {
	return quoteFixedIce(o, support, opening, terrain, fixedIceReceiver{
		kind: water.ShelfIceSupport, surface: runoff.ShelfTopSurface, name: "shelf", stage: water.StageShelfCloudSnowV3,
	})
}

func quoteFixedIce(o Offer, support water.IceSupport, opening water.IceSupportStockV3, terrain ShelfTerrain, receiver fixedIceReceiver) (ShelfPlan, error) {
	if !o.valid() || support.Cell != o.Cell || support.AreaM2 != o.AreaM2 || support.ID != opening.SupportID ||
		opening.Snow.Kg < 0 {
		return ShelfPlan{}, fmt.Errorf("cloud landing: mismatching exact %s receiver or cut", receiver.name)
	}
	p := ShelfPlan{offer: o, receiver: receiver, support: support, before: opening, staged: opening}
	if support.Kind != receiver.kind || support.SourcePoints <= 0 {
		p.reasons = append(p.reasons, "no proved "+receiver.name+" surface")
		return p, nil
	}
	due := o.allowable()
	origin := runoff.RunoffOrigin{CellID: o.Cell, Surface: receiver.surface, IceSupportID: support.ID}
	rain := due.LiquidKg
	known := false
	if terrain != nil {
		area, ok := terrain.SourceAreaM2(origin)
		known = ok && area == support.AreaM2
	}
	if rain > 0 && !known {
		p.reasons = append(p.reasons, "no same-source "+receiver.name+" terrain liquid intake")
		rain = 0
	}
	snow := min(due.IceKg, math.MaxInt64-opening.Snow.Kg)
	stage, err := receiver.stage(support, opening, snow)
	if err != nil {
		return ShelfPlan{}, err
	}
	p.staged = stage
	if snow < due.IceKg {
		p.reasons = append(p.reasons, receiver.name+" snow inventory cannot represent the whole parcel")
	}
	requestedRain, requestedSnow := min(rain, o.Request.LiquidKg), min(snow, o.Request.IceKg)
	for _, part := range []struct {
		label  string
		amount int64
		solid  bool
		extra  bool
	}{{"rain/request", requestedRain, false, false}, {"snow/request", requestedSnow, true, false},
		{"rain/extra", rain - requestedRain, false, true}, {"snow/extra", snow - requestedSnow, true, true}} {
		if part.amount == 0 {
			continue
		}
		posting := ShelfPosting{ReceiptID: o.id() + "/" + receiver.name + "/" + part.label, Extra: part.extra}
		if part.solid {
			posting.Snow.Kg = part.amount // already solid, −Lf accounted at the receiver
		} else {
			posting.Rain = runoff.RunoffInput{From: origin, Parcel: runoff.Liquid{Kg: part.amount}}
		}
		p.posts = append(p.posts, posting)
	}
	return p, nil
}

func (p ShelfPlan) Application() ShelfApplication {
	return ShelfApplication{Before: p.before, IceWithActualSnow: p.staged, Postings: append([]ShelfPosting(nil), p.posts...)}
}

// ConfirmShelf checks actual phase-local receipts and the staged snow account.
// Pass the staged stock the ordinary shelf phase step really consumed (before
// melt, annual admission and calving), not its later net stock difference.
// Any subsequently stranded rain remains in its true terrestrial receiver.
func (p ShelfPlan) ConfirmShelf(cut, schedule string, consumed water.IceSupportStockV3, receipts []ShelfReceipt) (ShelfResult, error) {
	return p.confirmFixedIce(water.ShelfIceSupport, cut, schedule, consumed, receipts)
}

func (p ShelfPlan) confirmFixedIce(kind water.IceSupportKind, cut, schedule string, consumed water.IceSupportStockV3, receipts []ShelfReceipt) (ShelfResult, error) {
	if p.receiver.kind != kind || !p.offer.valid() || cut != p.offer.OpeningCut || schedule != p.offer.ScheduleID || len(receipts) != len(p.posts) {
		return ShelfResult{}, fmt.Errorf("cloud landing: unrelated or incomplete fixed-ice receiving acknowledgment")
	}
	actual := make(map[string]ShelfReceipt, len(receipts))
	for _, receipt := range receipts {
		if _, seen := actual[receipt.ReceiptID]; seen {
			return ShelfResult{}, fmt.Errorf("cloud landing: duplicate fixed-ice receiving receipt")
		}
		actual[receipt.ReceiptID] = receipt
	}
	paid := Phases{}
	result := ShelfResult{Reasons: append([]string(nil), p.reasons...)}
	for _, post := range p.posts {
		r, found := actual[post.ReceiptID]
		if !found || r.ShelfPosting != post {
			return ShelfResult{}, fmt.Errorf("cloud landing: changed actual fixed-ice receiving receipt")
		}
		result.Receipts = append(result.Receipts, r)
		if r.Accepted {
			paid.LiquidKg += post.Rain.Parcel.Kg
			paid.IceKg += post.Snow.Kg
			result.Application.Postings = append(result.Application.Postings, post)
		} else {
			result.Reasons = append(result.Reasons, "same-cut "+p.receiver.name+" receiving parcel was refused")
		}
	}
	want := p.before
	if paid.IceKg != 0 {
		var err error
		want, err = p.receiver.stage(p.support, p.before, paid.IceKg)
		if err != nil {
			return ShelfResult{}, err
		}
	}
	if consumed != want {
		return ShelfResult{}, fmt.Errorf("cloud landing: ordinary %s step did not consume the actual old-cloud snow parcel once", p.receiver.name)
	}
	result.Application.Before, result.Application.IceWithActualSnow = p.before, consumed
	var err error
	result.Confirmation, err = p.offer.confirmation(paid)
	return result, err
}
