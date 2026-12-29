package cloudfalloutaudit

import (
	"fmt"
	"math"
	"math/big"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/cloudlanding"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

func stableAllowed(o cloudlanding.Offer) cloudlanding.Phases {
	p := o.Due
	if !o.ExtraLiquid {
		p.LiquidKg = min(p.LiquidKg, o.Request.LiquidKg)
	}
	if !o.ExtraIce {
		p.IceKg = min(p.IceKg, o.Request.IceKg)
	}
	return p
}
func stableSolid(p water.IceSupportParcel) bool {
	if p.Kg < 0 || words(p.ColdJ).Sign() > 0 || p.Kg == 0 && p.ColdJ != (model.WideJ{}) {
		return false
	}
	return p.Kg == 0 || sum(new(big.Int).Mul(words(p.ColdJ), num(1000)), product(p.Kg, 2050*273150)).Sign() > 0
}
func stableBareStage(o cloudlanding.Offer, b water.DryStateV3, paid cloudlanding.Phases) (water.DrySettledV3, error) {
	capacity := product(o.AreaM2, 150)
	if !capacity.IsInt64() || num(b.SoilLiquidKg).Cmp(capacity) > 0 || b.SoilLiquidKg < 0 || !stableSolid(b.Snow) || !nonnegative(paid) {
		return water.DrySettledV3{}, fmt.Errorf("C stable audit: invalid true bare source/capacity")
	}
	total := sum(num(b.SoilLiquidKg), num(paid.LiquidKg))
	snow := sum(num(b.Snow.Kg), num(paid.IceKg))
	if !total.IsInt64() || !snow.IsInt64() {
		return water.DrySettledV3{}, fmt.Errorf("C stable audit: bare admitted parcel exceeds representation")
	}
	z := b
	z.SoilLiquidKg = min(total.Int64(), capacity.Int64())
	z.Snow.Kg = snow.Int64()
	return water.DrySettledV3{Stock: z, RunoffKg: total.Int64() - z.SoilLiquidKg}, nil
}
func stableBarePlan(o cloudlanding.Offer, b water.DryStateV3, knownArea int64) (water.DrySettledV3, runoff.RunoffInput, []cloudlanding.BarePosting, error) {
	if err := checkOffer(o); err != nil {
		return water.DrySettledV3{}, runoff.RunoffInput{}, nil, err
	}
	if _, err := stableBareStage(o, b, cloudlanding.Phases{}); err != nil {
		return water.DrySettledV3{}, runoff.RunoffInput{}, nil, err
	}
	due := stableAllowed(o)
	due.LiquidKg = min(due.LiquidKg, math.MaxInt64-b.SoilLiquidKg)
	due.IceKg = min(due.IceKg, math.MaxInt64-b.Snow.Kg)
	stage, err := stableBareStage(o, b, due)
	if err != nil {
		return stage, runoff.RunoffInput{}, nil, err
	}
	if knownArea != o.AreaM2 && stage.RunoffKg > 0 {
		due.LiquidKg -= stage.RunoffKg
		stage, err = stableBareStage(o, b, due)
		if err != nil {
			return stage, runoff.RunoffInput{}, nil, err
		}
	}
	var in runoff.RunoffInput
	if stage.RunoffKg > 0 {
		in = runoff.RunoffInput{From: runoff.RunoffOrigin{CellID: o.Cell, Surface: runoff.BareLandSurface, IceSupportID: -1}, Parcel: runoff.Liquid{Kg: stage.RunoffKg}}
	}
	r, s := min(o.Request.LiquidKg, due.LiquidKg), min(o.Request.IceKg, due.IceKg)
	var posts []cloudlanding.BarePosting
	for _, g := range []struct {
		name  string
		p     cloudlanding.Phases
		extra bool
	}{{"rain/request", cloudlanding.Phases{LiquidKg: r}, false}, {"snow/request", cloudlanding.Phases{IceKg: s}, false}, {"rain/extra", cloudlanding.Phases{LiquidKg: due.LiquidKg - r}, true}, {"snow/extra", cloudlanding.Phases{IceKg: due.IceKg - s}, true}} {
		if g.p != (cloudlanding.Phases{}) {
			posts = append(posts, cloudlanding.BarePosting{ReceiptID: landingID(o) + "/bare/" + g.name, Phases: g.p, Extra: g.extra})
		}
	}
	return stage, in, posts, nil
}

// CheckBareStable independently checks actual native bare receiving groups.
// Basic same-site payment cannot stand in for a separate extra phase receipt.
func CheckBareStable(o cloudlanding.Offer, b water.DryStateV3, consumed water.DryStateV3, knownArea int64, receipts []cloudlanding.BareReceipt, actualIntake []runoff.RunoffInput) (MaterialProof, error) {
	_, _, posts, err := stableBarePlan(o, b, knownArea)
	if err != nil {
		return MaterialProof{}, err
	}
	if len(posts) != len(receipts) {
		return MaterialProof{}, fmt.Errorf("C stable audit: bare receiving phase groups missing/extra")
	}
	paid := cloudlanding.Phases{}
	var ids []string
	for i, p := range posts {
		r := receipts[i]
		if r.BarePosting != p {
			return MaterialProof{}, fmt.Errorf("C stable audit: bare original/request/extra receipt changed at site=%s index=%d", o.SiteID, i)
		}
		if r.Accepted {
			if err := addKg(&paid.LiquidKg, p.LiquidKg); err != nil {
				return MaterialProof{}, err
			}
			if err := addKg(&paid.IceKg, p.IceKg); err != nil {
				return MaterialProof{}, err
			}
			ids = append(ids, p.ReceiptID)
		}
	}
	z, err := stableBareStage(o, b, paid)
	if err != nil {
		return MaterialProof{}, err
	}
	if consumed != z.Stock {
		return MaterialProof{}, fmt.Errorf("C stable audit: ordinary bare step did not consume exact old-cloud material/cold/carry")
	}
	var want []runoff.RunoffInput
	if z.RunoffKg > 0 {
		if knownArea != o.AreaM2 {
			return MaterialProof{}, fmt.Errorf("C stable audit: bare overflow lacks exact owning terrain intake")
		}
		want = []runoff.RunoffInput{{From: runoff.RunoffOrigin{CellID: o.Cell, Surface: runoff.BareLandSurface, IceSupportID: -1}, Parcel: runoff.Liquid{Kg: z.RunoffKg}}}
	}
	if !slices.Equal(want, actualIntake) {
		return MaterialProof{}, fmt.Errorf("C stable audit: actual cloud bare overflow lost/wrong-owner/double-counted kg or 0C J")
	}
	return material(o, paid, landingID(o)+"/material", landingID(o)+"/extra-liquid", landingID(o)+"/extra-solid", ids)
}

type stableFixedPlan struct {
	before, staged water.IceSupportStockV3
	origin         runoff.RunoffOrigin
	posts          []cloudlanding.ShelfPosting
}

func deriveStableFixed(o cloudlanding.Offer, s water.IceSupport, b water.IceSupportStockV3, knownArea int64, grounded bool) (stableFixedPlan, error) {
	var p stableFixedPlan
	if err := checkOffer(o); err != nil {
		return p, err
	}
	kind, name, surface := water.ShelfIceSupport, "shelf", runoff.ShelfTopSurface
	if grounded {
		kind, name, surface = water.GroundedIceSupport, "grounded", runoff.GroundedIceSurface
	}
	if s.Kind != kind || s.Cell != o.Cell || s.AreaM2 != o.AreaM2 || s.ID != b.SupportID || !stableSolid(b.Snow) || !stableSolid(b.SMB) || b.SMBRem < 0 || b.SMBRem >= 3650 || b.OpeningSnowKg < 0 || b.PersistentSnowKg < 0 || b.PersistentSnowKg > min(b.OpeningSnowKg, b.Snow.Kg) {
		return p, fmt.Errorf("C stable audit: wrong/invalid original %s support", name)
	}
	p.before, p.staged = b, b
	p.origin = runoff.RunoffOrigin{CellID: o.Cell, Surface: surface, IceSupportID: s.ID}
	due := stableAllowed(o)
	if s.SourcePoints <= 0 {
		due = cloudlanding.Phases{}
	}
	if knownArea != s.AreaM2 {
		due.LiquidKg = 0
	}
	due.IceKg = min(due.IceKg, math.MaxInt64-b.Snow.Kg)
	p.staged.Snow.Kg += due.IceKg
	r, snow := min(due.LiquidKg, o.Request.LiquidKg), min(due.IceKg, o.Request.IceKg)
	for _, g := range []struct {
		name         string
		kg           int64
		solid, extra bool
	}{{"rain/request", r, false, false}, {"snow/request", snow, true, false}, {"rain/extra", due.LiquidKg - r, false, true}, {"snow/extra", due.IceKg - snow, true, true}} {
		if g.kg == 0 {
			continue
		}
		q := cloudlanding.ShelfPosting{ReceiptID: landingID(o) + "/" + name + "/" + g.name, Extra: g.extra}
		if g.solid {
			q.Snow.Kg = g.kg
		} else {
			q.Rain = runoff.RunoffInput{From: p.origin, Parcel: runoff.Liquid{Kg: g.kg}}
		}
		p.posts = append(p.posts, q)
	}
	return p, nil
}

// Grounded and shelf use different actual immutable support and terrain kinds.
// Grounded is never authorized by calling a shelf proof with a renamed label.
func CheckFixedStable(o cloudlanding.Offer, s water.IceSupport, b, consumed water.IceSupportStockV3, knownArea int64, receipts []cloudlanding.ShelfReceipt, actualIntake []runoff.RunoffInput, grounded bool) (MaterialProof, error) {
	plan, err := deriveStableFixed(o, s, b, knownArea, grounded)
	if err != nil {
		return MaterialProof{}, err
	}
	if len(receipts) != len(plan.posts) {
		return MaterialProof{}, fmt.Errorf("C stable audit: actual fixed request/extra phase groups missing")
	}
	paid := cloudlanding.Phases{}
	var ids []string
	for i, p := range plan.posts {
		r := receipts[i]
		if r.ShelfPosting != p {
			return MaterialProof{}, fmt.Errorf("C stable audit: fixed actual phase/origin/extra group changed site=%s index=%d", o.SiteID, i)
		}
		if r.Accepted {
			if err := addKg(&paid.LiquidKg, p.Rain.Parcel.Kg); err != nil {
				return MaterialProof{}, err
			}
			if err := addKg(&paid.IceKg, p.Snow.Kg); err != nil {
				return MaterialProof{}, err
			}
			ids = append(ids, p.ReceiptID)
		}
	}
	want := b
	mass := sum(num(b.Snow.Kg), num(paid.IceKg))
	if !mass.IsInt64() {
		return MaterialProof{}, fmt.Errorf("C stable audit: actual fixed snow overflow")
	}
	want.Snow.Kg = mass.Int64()
	if consumed != want {
		return MaterialProof{}, fmt.Errorf("C stable audit: ordinary fixed step consumed wrong snow/cold/day/SMB/carry")
	}
	var in []runoff.RunoffInput
	if paid.LiquidKg > 0 {
		in = []runoff.RunoffInput{{From: plan.origin, Parcel: runoff.Liquid{Kg: paid.LiquidKg}}}
	}
	if !slices.Equal(in, actualIntake) {
		return MaterialProof{}, fmt.Errorf("C stable audit: actual fixed cloud rain intake lost its real source or 0C J")
	}
	return material(o, paid, landingID(o)+"/material", landingID(o)+"/extra-liquid", landingID(o)+"/extra-solid", ids)
}
