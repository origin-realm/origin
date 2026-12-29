package cloudfalloutaudit

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/water/cloudlanding"
)

type wetGroup struct {
	kind  string
	extra bool
	posts map[string]wetstep.Posting
}

// CheckWetLanding consumes the actual post-opening-E stock and ORIGINAL
// submitted cloud posts, then matches the complete final native receipt set.
// It independently checks the phase/reference-H shapes and the single named
// open-snow window; it never calls QuoteWet, ConfirmWet or a heat producer.
// The enclosing complete wet state/face audit remains a separate requirement.
func CheckWetLanding(o cloudlanding.Offer, node int, support wetstep.Support, opening wetstep.NodeStock, cloudPosts []wetstep.Posting, prior []wetstep.PostingReceipt, final []wetstep.PostingReceipt) (MaterialProof, error) {
	if err := checkWetLandingRecipient(o, node, support, opening); err != nil {
		return MaterialProof{}, err
	}
	receipts, err := indexWetReceipts(prior, final)
	if err != nil {
		return MaterialProof{}, err
	}
	return receipts.checkLanding(o, node, support, opening, cloudPosts)
}

func checkWetLandingRecipient(o cloudlanding.Offer, node int, support wetstep.Support, opening wetstep.NodeStock) error {
	if err := checkOffer(o); err != nil {
		return err
	}
	if node < 0 || support.Cell != o.Cell || support.AreaM2 != o.AreaM2 || support.AreaM2 > math.MaxInt64/900 || opening.Column.LiquidKg < 0 || opening.Column.IceKg < 0 || opening.FloatingSnowKg < 0 || opening.IcebergKg < 0 {
		return fmt.Errorf("C fallout audit: changed actual wet recipient/node/stock")
	}
	return nil
}

func (receipts *wetReceiptIndex) checkLanding(o cloudlanding.Offer, node int, support wetstep.Support, opening wetstep.NodeStock, cloudPosts []wetstep.Posting) (MaterialProof, error) {
	if support.Class != wetstep.CertifiedOpen || opening.Column.LiquidKg == 0 {
		if len(cloudPosts) != 0 {
			return MaterialProof{}, fmt.Errorf("C fallout audit: closed/under-shelf/empty node acquired cloud posts")
		}
		// Absent old-cloud authority does not invalidate the original ordinary
		// local snowfall law (e.g. UnknownClosed). Preserve only the actual
		// ordinary payment; neither a new shared window nor old heat exists here.
		p, err := material(o, cloudlanding.Phases{}, "", "", "", nil)
		if err != nil {
			return MaterialProof{}, err
		}
		ordinary, err := receipts.ordinarySnowHeat(node, nil)
		if err != nil {
			return MaterialProof{}, err
		}
		p.wetNode = node
		p.ordinarySnowJ, err = encode(ordinary)
		return p, err
	}
	type label struct {
		key, kind, part string
		extra           bool
	}
	labels := make(map[string]label)
	base := landingID(o)
	for _, part := range []struct {
		name  string
		extra bool
	}{{"request", false}, {"extra", true}} {
		for _, kind := range []string{"rain", "dry-snow", "open-snow"} {
			key := kind + "/" + part.name
			if kind == "open-snow" {
				labels[base+"/"+key+":heat"] = label{key, kind, "heat", part.extra}
				labels[base+"/"+key+":liquid"] = label{key, kind, "liquid", part.extra}
			} else {
				labels[base+"/"+key] = label{key, kind, "material", part.extra}
			}
		}
	}
	groups := make(map[string]*wetGroup)
	order := []string{}
	seen := make(map[string]bool)
	for _, p := range cloudPosts {
		l, ok := labels[p.ReceiptID]
		if !ok || seen[p.ReceiptID] || receipts.byID[p.ReceiptID].fromOpening || p.Node != node || p.SourceSurfaceID != o.SurfaceID {
			return MaterialProof{}, fmt.Errorf("C fallout audit: cloud receipt borrowed another site/node/phase or opening posting")
		}
		seen[p.ReceiptID] = true
		if _, ok := groups[l.key]; !ok {
			groups[l.key] = &wetGroup{kind: l.kind, extra: l.extra, posts: make(map[string]wetstep.Posting)}
			order = append(order, l.key)
		}
		groups[l.key].posts[l.part] = p
		r, ok := receipts.receipt(p.ReceiptID)
		if !ok || r.Posting != p {
			return MaterialProof{}, fmt.Errorf("C fallout audit: missing or altered final original cloud posting")
		}
	}
	den := support.AreaM2 * 900
	covered := min(opening.Column.IceKg, den)
	dryDue := new(big.Int).Quo(product(o.Due.IceKg, covered), num(den)).Int64()
	allowed := o.Due
	if !o.ExtraLiquid {
		allowed.LiquidKg = min(allowed.LiquidKg, o.Request.LiquidKg)
	}
	if !o.ExtraIce {
		allowed.IceKg = min(allowed.IceKg, o.Request.IceKg)
	}
	// The physical partition uses the already policy-limited offer.
	dryDue = new(big.Int).Quo(product(allowed.IceKg, covered), num(den)).Int64()
	openDue := allowed.IceKg - dryDue
	openArea := (den - covered) / 900
	flotation := new(big.Int).Quo(product(opening.Column.IceKg, 108), num(917))
	roomDry := difference(flotation, num(opening.FloatingSnowKg))
	if roomDry.Sign() < 0 {
		roomDry.SetInt64(0)
	}
	wantDry := int64(0)
	if covered/900 > 0 {
		wantDry = dryDue
		if roomDry.IsInt64() {
			wantDry = min(wantDry, roomDry.Int64())
		}
	}
	wantRain := min(allowed.LiquidKg, math.MaxInt64-opening.Column.LiquidKg)
	threshold := new(big.Int).Quo(product(opening.Column.LiquidKg, -16_359*1800), num(4000))
	available := difference(words(opening.Column.LiquidSensibleJ), threshold)
	if available.Sign() < 0 {
		available.SetInt64(0)
	}
	available.Mul(available, num(openArea)).Quo(available, num(support.AreaM2))
	room := math.MaxInt64 - opening.Column.LiquidKg - wantRain
	oldLimit := min(room, openDue)
	combined := oldLimit + min(room-oldLimit, o.Request.IceKg)
	warmKg := new(big.Int).Quo(available, num(lf))
	wantOpen := oldLimit
	if warmKg.IsInt64() {
		wantOpen = min(wantOpen, warmKg.Int64())
	}
	warmBudget := new(big.Int).Set(available)
	if warmKg.Cmp(num(combined)) > 0 {
		warmBudget.Set(product(combined, lf))
	} else {
		warmBudget.Set(product(warmKg.Int64(), lf))
	}
	var plannedRain, plannedDry, plannedOpen, requestedRain, requestedIce int64
	paid, extra := cloudlanding.Phases{}, cloudlanding.Phases{}
	var ids []string
	reserved := new(big.Int)
	hInto := new(big.Int)
	for _, key := range order {
		g := groups[key]
		wantCount := 1
		if g.kind == "open-snow" {
			wantCount = 2
		}
		if len(g.posts) != wantCount {
			return MaterialProof{}, fmt.Errorf("C fallout audit: incomplete atomic cloud heat/material group")
		}
		var kg int64
		var expected []wetstep.Posting
		switch g.kind {
		case "rain":
			p := g.posts["material"]
			kg = p.LiquidKg
			if err := addKg(&plannedRain, kg); err != nil {
				return MaterialProof{}, err
			}
			expected = []wetstep.Posting{{ReceiptID: p.ReceiptID, SourceSurfaceID: o.SurfaceID, Node: node, Kind: wetstep.Rain, SurfaceSupportM2: support.AreaM2, LiquidKg: kg}}
		case "dry-snow":
			p := g.posts["material"]
			kg = p.FloatingSnowKg
			if err := addKg(&plannedDry, kg); err != nil {
				return MaterialProof{}, err
			}
			j, err := encode(product(-lf, kg))
			if err != nil {
				return MaterialProof{}, err
			}
			expected = []wetstep.Posting{{ReceiptID: p.ReceiptID, SourceSurfaceID: o.SurfaceID, Node: node, Kind: wetstep.Snow, SurfaceSupportM2: covered / 900, FloatingSnowKg: kg, CounterpartHIntoNodeJ: j}}
		case "open-snow":
			p := g.posts["liquid"]
			q := g.posts["heat"]
			kg = p.LiquidKg
			if err := addKg(&plannedOpen, kg); err != nil {
				return MaterialProof{}, err
			}
			cost := product(lf, kg)
			pos, err := encode(cost)
			if err != nil {
				return MaterialProof{}, err
			}
			neg, err := encode(new(big.Int).Neg(cost))
			if err != nil {
				return MaterialProof{}, err
			}
			expected = []wetstep.Posting{{ReceiptID: q.ReceiptID, SourceSurfaceID: o.SurfaceID, Node: node, Kind: wetstep.HeatOnly, LiquidSensibleJ: neg, CounterpartHIntoNodeJ: neg}, {ReceiptID: p.ReceiptID, SourceSurfaceID: o.SurfaceID, Node: node, Kind: wetstep.OpenSnowMelt, SurfaceSupportM2: openArea, LiquidKg: kg, MeltHeatIntoNodeJ: pos}}
			reserved.Add(reserved, cost)
		}
		if kg <= 0 {
			return MaterialProof{}, fmt.Errorf("C fallout audit: nonpositive or wrong-phase cloud group")
		}
		if !g.extra {
			to := &requestedIce
			if g.kind == "rain" {
				to = &requestedRain
			}
			if err := addKg(to, kg); err != nil {
				return MaterialProof{}, err
			}
		} else if g.kind == "rain" && !o.ExtraLiquid || g.kind != "rain" && !o.ExtraIce {
			return MaterialProof{}, fmt.Errorf("C fallout audit: inactive extra phase was submitted")
		}
		first, _ := receipts.receipt(expected[0].ReceiptID)
		accepted := first.Accepted
		for _, p := range expected {
			a, _ := receipts.receipt(p.ReceiptID)
			if a.Posting != p || a.Accepted != accepted {
				return MaterialProof{}, fmt.Errorf("C fallout audit: mistyped or half-accepted cloud heat/material atom")
			}
			if a.Accepted {
				ids = append(ids, p.ReceiptID)
				hInto.Add(hInto, words(p.CounterpartHIntoNodeJ))
			}
		}
		if accepted {
			to, extraTo := &paid.IceKg, &extra.IceKg
			if g.kind == "rain" {
				to, extraTo = &paid.LiquidKg, &extra.LiquidKg
			}
			if err := addKg(to, kg); err != nil {
				return MaterialProof{}, err
			}
			if g.extra {
				if err := addKg(extraTo, kg); err != nil {
					return MaterialProof{}, err
				}
			}
		}
	}
	if plannedRain != wantRain || plannedDry != wantDry || plannedOpen != wantOpen || requestedRain > o.Request.LiquidKg || requestedIce > o.Request.IceKg {
		return MaterialProof{}, fmt.Errorf("C fallout audit: planned wet cloud material differs from actual old-stock/contact/heat law")
	}
	ordinary, err := receipts.ordinarySnowHeat(node, seen)
	if err != nil {
		return MaterialProof{}, err
	}
	if sum(reserved, ordinary).Cmp(warmBudget) > 0 {
		return MaterialProof{}, fmt.Errorf("C fallout audit: ordinary snow reused a joule already reserved by old cloud in this same cut")
	}
	if paid.LiquidKg-o.Request.LiquidKg > extra.LiquidKg || paid.IceKg-o.Request.IceKg > extra.IceKg {
		return MaterialProof{}, fmt.Errorf("C fallout audit: cloud surplus lacks separately accepted same-phase native group")
	}
	if err := equal("actual cloud net H into wet receiver", hInto, product(-lf, paid.IceKg)); err != nil {
		return MaterialProof{}, err
	}
	p, err := material(o, paid, base+"/material", base+"/extra-liquid", base+"/extra-solid", ids)
	if err != nil {
		return MaterialProof{}, err
	}
	p.wetNode = node
	p.wetReservedJ, err = encode(reserved)
	if err != nil {
		return MaterialProof{}, err
	}
	p.wetRemainingJ, err = encode(difference(warmBudget, reserved))
	if err != nil {
		return MaterialProof{}, err
	}
	p.ordinarySnowJ, err = encode(ordinary)
	return p, err
}
