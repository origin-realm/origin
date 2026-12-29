package v3audit

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/internal/auditwhole"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/water"
)

func requestFromRaw(area int64, f model.Forcing, old water.WaterV3Carry) (water.WaterV3Requests, error) {
	if area <= 0 || f.PR < 0 || f.PRSN < 0 || old.PrecipRem < 0 || old.PrecipRem >= 1_000_000_000 || old.SnowfallRem < 0 || old.SnowfallRem >= 1_000_000_000 || old.EvapRem <= -1_000_000_000 || old.EvapRem >= 1_000_000_000 {
		return water.WaterV3Requests{}, fmt.Errorf("V3 audit: invalid raw water rate/carry")
	}
	integrate := func(rate int32, rem int64) (int64, int64, error) {
		return auditwhole.Daily(int64(rate), area, rem)
	}
	var out water.WaterV3Requests
	solid := min(f.PRSN, f.PR)
	rain, rRem, err := integrate(f.PR-solid, old.PrecipRem)
	if err != nil {
		return out, err
	}
	snow, sRem, err := integrate(solid, old.SnowfallRem)
	if err != nil {
		return out, err
	}
	e, eRem, err := integrate(f.Evap, old.EvapRem)
	if err != nil {
		return out, err
	}
	out.Requested = model.WaterV2Demand{RainKg: rain, SnowKg: snow, EvapKg: max(0, e), DewKg: max(0, -e)}
	out.Carry = water.WaterV3Carry{PrecipRem: rRem, SnowfallRem: sRem, EvapRem: eRem}
	out.SignedEvapKg = e
	out.SnowExcessRate = max(0, f.PRSN-f.PR)
	return out, nil
}

func demandWords(d model.WaterV2Demand) [4]int64 {
	return [4]int64{d.RainKg, d.SnowKg, d.DewKg, d.EvapKg}
}
func fromWords(v [4]int64) model.WaterV2Demand {
	return model.WaterV2Demand{RainKg: v[0], SnowKg: v[1], DewKg: v[2], EvapKg: v[3]}
}
func share(value, part, total int64) (int64, error) {
	return auditwhole.EmptyPrefix(value, part, total)
}

func partition(request model.WaterV2Demand, area int64, sites []exposure) ([]water.WaterV3SiteDemand, error) {
	out := make([]water.WaterV3SiteDemand, len(sites))
	var used int64
	var previous [4]int64
	for i, s := range sites {
		if s.area < 0 || area <= 0 || s.area > area-used {
			return nil, fmt.Errorf("V3 audit: invalid cumulative source area")
		}
		used += s.area
		var current, delta [4]int64
		for k, v := range demandWords(request) {
			prefix, err := share(v, used, area)
			if err != nil {
				return nil, fmt.Errorf("V3 audit divide cumulative mass: %w", err)
			}
			current[k] = prefix
			delta[k] = current[k] - previous[k]
		}
		out[i] = water.WaterV3SiteDemand{SiteID: s.id, Requested: fromWords(delta)}
		previous = current
	}
	return out, nil
}

func offerFromRaw(vapor int64, requests []water.WaterV3SiteDemand) ([]water.WaterV3SiteDemand, error) {
	totals := [4]big.Int{}
	for _, r := range requests {
		for k, v := range demandWords(r.Requested) {
			if v < 0 {
				return nil, fmt.Errorf("negative site request")
			}
			totals[k].Add(&totals[k], number(v))
		}
	}
	for _, v := range totals {
		if !v.IsInt64() {
			return nil, fmt.Errorf("site request overflow")
		}
	}
	need := sum(&totals[0], &totals[1], &totals[2])
	if !need.IsInt64() || vapor < 0 {
		return nil, fmt.Errorf("condensation request overflow")
	}
	available := min(vapor, need.Int64())
	rain, err := share(available, totals[0].Int64(), need.Int64())
	if err != nil {
		return nil, fmt.Errorf("V3 audit divide cumulative mass: %w", err)
	}
	precip := totals[0].Int64() + totals[1].Int64()
	rainAndSnow, err := share(available, precip, need.Int64())
	if err != nil {
		return nil, fmt.Errorf("V3 audit divide cumulative mass: %w", err)
	}
	paid := [4]int64{rain, rainAndSnow - rain, available - rainAndSnow, 0}
	out := make([]water.WaterV3SiteDemand, len(requests))
	var used, previous [4]int64
	for i, r := range requests {
		var prefix, delta [4]int64
		for k, v := range demandWords(r.Requested) {
			used[k] += v
			current, err := share(paid[k], used[k], totals[k].Int64())
			if err != nil {
				return nil, fmt.Errorf("V3 audit divide cumulative mass: %w", err)
			}
			prefix[k] = current
			delta[k] = prefix[k] - previous[k]
		}
		out[i] = water.WaterV3SiteDemand{SiteID: r.SiteID, Requested: fromWords(delta)}
		previous = prefix
	}
	return out, nil
}
