package v3audit

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water"
)

func threshold(area, capacity, tempMK int64) *big.Int {
	x := multiply(area, capacity)
	x.Mul(x, number(tempMK))
	return x.Add(x, number(500)).Quo(x, number(1000))
}

func (a *Auditor) checkIce(_ model.Grid, old, next v3.State, t v3.Trace, _ [][]exposure) error {
	return a.checkIceSettlements(old, next, t, nil)
}

func (a *Auditor) checkCloudIce(_ model.Grid, old, next v3.State, t v3.Trace, _ [][]exposure, ctx CloudAuditContext) error {
	return a.checkIceSettlements(old, next, t, &ctx)
}

func (a *Auditor) checkIceSettlements(old, next v3.State, t v3.Trace, cloud *CloudAuditContext) error {
	posts := make(map[int]wetstep.PostingReceipt)
	for _, p := range t.Wet.Postings {
		if p.Kind == wetstep.CalvedIceberg {
			if _, ok := posts[p.SourceSurfaceID]; ok {
				return fmt.Errorf("V3 audit: double calving from one independent source")
			}
			posts[p.SourceSurfaceID] = p
		}
	}
	for i, support := range a.ice {
		prior := old.Ice[i]
		prepared := t.Prepared.IceEvap[i].Stock
		if cloud != nil {
			consumed, present := cloud.FixedPrior[support.ID]
			if !present {
				return fmt.Errorf("cloud audit: actual fixed phase-consumed prior missing")
			}
			// Upstream evaporation was checked separately against its actual,
			// unmodified receipt; this is the later fixed-phase source.
			prepared = consumed
		}
		input := t.Plan.IceForcing[i]
		r := t.Ice[i]
		stock := next.Ice[i]
		f := r.Flux
		if r.Stock != stock || stock.SupportID != support.ID || stock.Day != next.Day || stock.SMBRem < 0 || stock.SMBRem >= 3650 || stock.OpeningSnowKg < 0 || stock.PersistentSnowKg < 0 || stock.PersistentSnowKg > min(stock.OpeningSnowKg, stock.Snow.Kg) {
			return fmt.Errorf("V3 audit: invalid fixed support day/age/carry endpoint")
		}
		if f.Snowfall != input.Snowfall || f.Frost != input.Frost || f.Sublimated != (water.IceSupportParcel{}) || f.SublimationHeatSpentJ != (model.WideJ{}) || f.ConductionJ != input.ConductionJ {
			return fmt.Errorf("V3 audit: actual fixed precipitation/phase receipt changed")
		}
		snowWithSnowfall, err := addSolid(prepared.Snow, input.Snowfall)
		if err != nil {
			return fmt.Errorf("V3 audit combine solid parcels: %w", err)
		}
		snow, err := addSolid(snowWithSnowfall, input.Frost)
		if err != nil {
			return fmt.Errorf("V3 audit combine solid parcels: %w", err)
		}
		snow.ColdJ, err = encodeWords(sum(joules(snow.ColdJ), joules(input.ConductionJ)))
		if err != nil {
			return fmt.Errorf("V3 audit encode exact joules: %w", err)
		}
		if !validSolid(snow) {
			return fmt.Errorf("V3 audit: snow conduction created heat without real solid")
		}
		if err := removal("fixed snow melt", snow, f.Melted, f.MeltHeatSpentJ, latentFusion); err != nil {
			return err
		}
		grant := difference(difference(joules(t.Prepared.FixedHeat[i].SensibleJ()), joules(input.ConductionJ)), threshold(support.AreaM2, 917*2050, 273150))
		if grant.Sign() < 0 {
			grant.SetInt64(0)
		}
		if err := same("fixed melt residual heat window", joules(input.MeltHeatJ), grant); err != nil {
			return err
		}
		if input.MeltRequestKg != snow.Kg {
			return fmt.Errorf("V3 audit: fixed source requested artificial snow cap")
		}
		wantMelt := largest(snow.Kg, func(kg int64) bool { return phaseCost(snow, kg, latentFusion).Cmp(grant) <= 0 })
		if f.Melted.Kg != wantMelt {
			return fmt.Errorf("V3 audit: fixed melt did not realize whole affordable source")
		}
		snow, err = leftParcel(snow, f.Melted)
		if err != nil {
			return fmt.Errorf("V3 audit remove solid parcel: %w", err)
		}
		persistent := max(0, prepared.PersistentSnowKg-f.Melted.Kg)
		eligible := int64(0)
		opening := prepared.OpeningSnowKg
		if next.Day%365 == 0 {
			eligible = min(persistent, max(0, snow.Kg-opening))
		}
		if f.SMBAdmission.Kg != eligible || joules(f.SMBAdmission.ColdJ).Cmp(parcelShare(snow, eligible)) != 0 {
			return fmt.Errorf("V3 audit: aged snow/SMB admission lost source/cold")
		}
		snow, err = leftParcel(snow, f.SMBAdmission)
		if err != nil {
			return fmt.Errorf("V3 audit remove solid parcel: %w", err)
		}
		if next.Day%365 == 0 {
			opening, persistent = snow.Kg, snow.Kg
		}
		if stock.Snow != snow || stock.OpeningSnowKg != opening || stock.PersistentSnowKg != persistent {
			return fmt.Errorf("V3 audit: source snow/cold/age endpoint mismatch")
		}
		if !validSolid(stock.SMB) {
			return fmt.Errorf("V3 audit: invalid SMB material/cold owner")
		}
		requested, carry := int64(0), prior.SMBRem
		if support.Calving != nil {
			if prior.SMB.Kg == 0 {
				carry = 0
			} else {
				requested = prior.SMB.Kg/3650 + (prior.SMB.Kg%3650+prior.SMBRem)/3650
				carry = (prior.SMB.Kg%3650 + prior.SMBRem) % 3650
				if requested == prior.SMB.Kg {
					carry = 0
				}
			}
		}
		p, posted := posts[support.ID]
		calved := water.IceSupportParcel{}
		if requested > 0 {
			if !posted {
				return fmt.Errorf("V3 audit: source-calving offer missing from final wet transaction")
			}
			route := support.Calving
			expectedCold := parcelShare(prior.SMB, requested)
			calvingEnthalpyJ, err := encodeWords(difference(expectedCold, multiply(requested, latentFusion)))
			if err != nil {
				return fmt.Errorf("V3 audit encode exact joules: %w", err)
			}
			calvingColdJ, err := encodeWords(expectedCold)
			if err != nil {
				return fmt.Errorf("V3 audit encode exact joules: %w", err)
			}
			expected := wetstep.Posting{ReceiptID: fmt.Sprintf("calving-v3/%s/%d/%d/%d", t.OpeningCut, support.ID, route.BasinID, route.WetNodeID), SupportEvidenceID: route.SupportEvidenceID, SourceSurfaceID: support.ID, Node: route.WetNodeID, Kind: wetstep.CalvedIceberg, IcebergKg: requested, IcebergSensibleJ: calvingColdJ, CounterpartHIntoNodeJ: calvingEnthalpyJ}
			if p.Posting != expected {
				return fmt.Errorf("V3 audit: calving wet credit is not source's exact cold parcel")
			}
			if p.Accepted {
				acceptedColdJ, err := encodeWords(expectedCold)
				if err != nil {
					return fmt.Errorf("V3 audit encode exact joules: %w", err)
				}
				calved = water.IceSupportParcel{Kg: requested, ColdJ: acceptedColdJ}
			} else {
				carry = prior.SMBRem
			}
		} else if posted {
			return fmt.Errorf("V3 audit: unrequested or same-day-SMB calving occurred")
		}
		if f.Calved != calved {
			return fmt.Errorf("V3 audit: rejected solid was debited or accepted solid unpaired")
		}
		remainingSMB, err := leftParcel(prior.SMB, calved)
		if err != nil {
			return fmt.Errorf("V3 audit remove solid parcel: %w", err)
		}
		smb, err := addSolid(remainingSMB, f.SMBAdmission)
		if err != nil {
			return fmt.Errorf("V3 audit combine solid parcels: %w", err)
		}
		if stock.SMB != smb || stock.SMBRem != carry {
			return fmt.Errorf("V3 audit: source SMB/cold/rate fraction endpoint mismatch")
		}
		if support.Calving == nil || posted && !p.Accepted {
			if f.StrandedSMBKg != smb.Kg {
				return fmt.Errorf("V3 audit: stranded solid count is not its real owner")
			}
		}
		delete(posts, support.ID)
	}
	if len(posts) != 0 {
		return fmt.Errorf("V3 audit: unbound ice source posted material")
	}
	return nil
}
