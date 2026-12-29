package cloudfalloutaudit

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"slices"

	"github.com/origin-realm/origin/world/earth/v3/cloudc"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

// CheckSettlement credits actual same-site same-phase material FIRST. A
// preview does not produce a MaterialProof. Dew/frost never enters this API.
func CheckSettlement(a Authorization, proofs []MaterialProof, ack cloud.ScheduledFalloutReceiptV3, actual cloud.FalloutSettlementV3) error {
	f := a.forecast
	if !a.valid || !f.valid || ack.OpeningCut != f.opening.OpeningCut || ack.ScheduleID != f.schedule.ID {
		return fmt.Errorf("C fallout audit: source settlement crossed a cut/schedule")
	}
	requests := make(map[string]cloud.FalloutRequestV3)
	for _, r := range f.opening.Requests {
		requests[r.SiteID] = r
	}
	bySite := make(map[string]MaterialProof)
	claimed := map[string]bool{}
	claim := func(id string) error {
		if id == "" || claimed[id] {
			return fmt.Errorf("C fallout audit: actual receiver proof reused across site/phase/extra")
		}
		claimed[id] = true
		return nil
	}
	for _, p := range proofs {
		authorized, ok := a.offers[p.offer.SiteID]
		if !ok || p.offer != authorized || !p.valid || p.offer.OpeningCut != ack.OpeningCut || p.offer.ScheduleID != ack.ScheduleID {
			return fmt.Errorf("C fallout audit: source used a forecast/boolean instead of a checked receiver")
		}
		r, ok := requests[p.offer.SiteID]
		if !ok || p.offer.Request.LiquidKg != r.RainKg || p.offer.Request.IceKg != r.SnowKg {
			return fmt.Errorf("C fallout audit: receiver proof refers to another site's phase request")
		}
		if _, ok := bySite[p.offer.SiteID]; ok {
			return fmt.Errorf("C fallout audit: duplicate physical receiver")
		}
		bySite[p.offer.SiteID] = p
		for _, id := range p.actualIDs {
			if err := claim(id); err != nil {
				return err
			}
		}
	}
	actualEndpoints := make(map[string]cloud.FalloutEndpointV3)
	for _, e := range ack.Endpoints {
		if _, ok := requests[e.SiteID]; !ok {
			return fmt.Errorf("C fallout audit: unknown site was credited")
		}
		if _, ok := actualEndpoints[e.SiteID]; ok {
			return fmt.Errorf("C fallout audit: repeated source endpoint")
		}
		p, ok := bySite[e.SiteID]
		expected := cloud.FalloutEndpointV3{SiteID: e.SiteID}
		if ok {
			expected = p.endpoint
		}
		if e != expected {
			return fmt.Errorf("C fallout audit: endpoint differs from actual independently checked material receipt")
		}
		actualEndpoints[e.SiteID] = e
	}
	want := cloud.FalloutSettlementV3{State: f.opening.Old, Carry: f.carry}
	for _, r := range f.opening.Requests {
		p, ok := bySite[r.SiteID]
		e := actualEndpoints[r.SiteID]
		if ok && (p.paid.LiquidKg > 0 || p.paid.IceKg > 0) && e != p.endpoint {
			return fmt.Errorf("C fallout audit: actually received cloud was not retired from its source")
		}
		if err := addKg(&want.AcceptedLiquidKg, e.LiquidKg); err != nil {
			return err
		}
		if err := addKg(&want.AcceptedIceKg, e.IceKg); err != nil {
			return err
		}
		l, i := min(r.RainKg, e.LiquidKg), min(r.SnowKg, e.IceKg)
		want.Sites = append(want.Sites, cloud.FalloutSitePaymentV3{SiteID: r.SiteID, RainCreditKg: l, SnowCreditKg: i, ExtraLiquidKg: e.LiquidKg - l, ExtraIceKg: e.IceKg - i, VaporRainRemainingKg: r.RainKg - l, VaporSnowRemainingKg: r.SnowKg - i})
	}
	if want.AcceptedLiquidKg > f.schedule.LiquidKg || want.AcceptedIceKg > f.schedule.IceKg {
		return fmt.Errorf("C fallout audit: actual receivers borrowed future/new or another column's cloud")
	}
	want.State.LiquidCloudKg -= want.AcceptedLiquidKg
	want.State.IceCloudKg -= want.AcceptedIceKg
	want.UnacceptedScheduledLiquidKg = f.schedule.LiquidKg - want.AcceptedLiquidKg
	want.UnacceptedScheduledIceKg = f.schedule.IceKg - want.AcceptedIceKg
	j, err := encode(product(-lf, want.AcceptedIceKg))
	if err != nil {
		return err
	}
	want.PhaseOutJ = j
	if actual.State != want.State || actual.Carry != want.Carry || actual.AcceptedLiquidKg != want.AcceptedLiquidKg || actual.AcceptedIceKg != want.AcceptedIceKg || actual.UnacceptedScheduledLiquidKg != want.UnacceptedScheduledLiquidKg || actual.UnacceptedScheduledIceKg != want.UnacceptedScheduledIceKg || actual.PhaseOutJ != want.PhaseOutJ || !slices.Equal(actual.Sites, want.Sites) {
		return fmt.Errorf("C fallout audit: old-cloud source/individual phase credit/retention/enthalpy or numerical carry differs")
	}
	return nil
}

// CheckFinalCarry is after ordinary vapor P and the separately verified legal
// held post-adjustment. It proves only old-phase survival and exact cloud kg;
// the real post-P thermal-window/phase audit may not be omitted by the host.
func CheckFinalCarry(settled cloud.FalloutSettlementV3, post cloud.DiagnosticResult, persisted cloud.FalloutCarryV3) error {
	p := post.Phase
	if post.FallLiquidKg != 0 || post.FallIceKg != 0 || p.CondensedLiquidKg < 0 || p.DepositedIceKg < 0 || p.ReEvaporatedLiquidKg < 0 || p.SublimatedIceKg < 0 || p.ReEvaporatedLiquidKg > settled.State.LiquidCloudKg || p.SublimatedIceKg > settled.State.IceCloudKg {
		return fmt.Errorf("C fallout audit: same old kg both fell and re-evaporated or a second cloud outlet was used")
	}
	for _, v := range []struct{ old, made, lost, after int64 }{{settled.State.LiquidCloudKg, p.CondensedLiquidKg, p.ReEvaporatedLiquidKg, post.State.LiquidCloudKg}, {settled.State.IceCloudKg, p.DepositedIceKg, p.SublimatedIceKg, post.State.IceCloudKg}} {
		if v.old < 0 || v.after < 0 {
			return fmt.Errorf("C fallout audit: negative retained cloud")
		}
		if err := equal("post ordinary+held old cloud individual pool", num(v.after), sum(num(v.old), num(v.made), num(-v.lost))); err != nil {
			return err
		}
	}
	want := settled.Carry
	if settled.State.LiquidCloudKg == p.ReEvaporatedLiquidKg {
		want.Liquid = cloud.DyadicFractionV3{}
	}
	if settled.State.IceCloudKg == p.SublimatedIceKg {
		want.Ice = cloud.DyadicFractionV3{}
	}
	if _, err := fraction(persisted.Liquid); err != nil {
		return err
	}
	if _, err := fraction(persisted.Ice); err != nil {
		return err
	}
	if persisted != want {
		return fmt.Errorf("C fallout audit: exhausted old phase passed its fractional progress into new cloud")
	}
	return nil
}

// CarryInventorySHA is an independent word framing for the NEW identity's
// persisted cloud/carry suffix. The native state hash must include these real
// words (not merely claim a field is covered); an outer native binding is
// still required to establish that its published state hash used this suffix.
func CarryInventorySHA(pools []cloudc.Inventory, carries []cloud.FalloutCarryV3) (string, error) {
	if len(pools) != len(carries) {
		return "", fmt.Errorf("C fallout audit: missing persistent phase carries")
	}
	h := sha256.New()
	h.Write([]byte("ORIGIN-C-FALLOUT-CLOUD-CARRY/1\x00"))
	var word [8]byte
	put := func(v uint64) { binary.LittleEndian.PutUint64(word[:], v); h.Write(word[:]) }
	put(uint64(len(pools)))
	for i, p := range pools {
		if p.LiquidKg < 0 || p.IceKg < 0 {
			return "", fmt.Errorf("C fallout audit: negative persisted cloud")
		}
		put(uint64(p.LiquidKg))
		put(uint64(p.IceKg))
		for _, c := range []cloud.DyadicFractionV3{carries[i].Liquid, carries[i].Ice} {
			if _, err := fraction(c); err != nil {
				return "", err
			}
			put(uint64(len(c.NumeratorHex)))
			h.Write([]byte(c.NumeratorHex))
			put(uint64(c.Shift))
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
