package earth

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
)

type V3ClockCarries struct {
	SHA256              string            `json:"sha256"`
	Denominators        V3ClockCarryBasis `json:"denominators"`
	NonzeroDryHeat      int               `json:"nonzero_dry_heat"`
	NonzeroDryWater     int               `json:"nonzero_dry_water"`
	NonzeroWetPressure  int               `json:"nonzero_wet_pressure"`
	NonzeroFixedIceSMB  int               `json:"nonzero_fixed_ice_smb"`
	NonzeroCloudLiquid  int               `json:"nonzero_cloud_liquid"`
	NonzeroCloudIce     int               `json:"nonzero_cloud_ice"`
	MaxCloudLiquidShift uint16            `json:"max_cloud_liquid_shift"`
	MaxCloudIceShift    uint16            `json:"max_cloud_ice_shift"`
}

// V3ClockProcessCut describes the legacy native daily boundary, not a clock
// that could resume a process halfway through an hourly/multirate schedule.
type V3ClockProcessCut struct {
	CompletedDay      int    `json:"completed_day"`
	NextDailyStep     int    `json:"next_daily_step"` // zero once the native horizon is reached
	Settlement        string `json:"settlement"`
	HourlyInFlight    string `json:"hourly_in_flight"`
	HourlySettledKeys string `json:"hourly_settled_keys"`
}

func v3ClockProcessAt(day int) V3ClockProcessCut {
	next := 0
	if day < v3ALimitDays {
		next = day + 1
	}
	return V3ClockProcessCut{CompletedDay: day, NextDailyStep: next,
		Settlement:     "closed-native-day; no unsettled daily transaction",
		HourlyInFlight: "not-modeled", HourlySettledKeys: "not-modeled"}
}

type V3ClockStockWitness struct {
	NonzeroRunoffStores int    `json:"nonzero_runoff_stores"`
	RunoffKg            string `json:"runoff_kg"`
	CloudLiquidKg       string `json:"cloud_liquid_kg"`
	CloudIceKg          string `json:"cloud_ice_kg"`
}

func v3ClockStockTotals(state cloudfallout.State) V3ClockStockWitness {
	var runoff, liquid, ice, kg big.Int
	var nonzero int
	for _, stock := range state.Core.Runoff {
		if stock.Kg != 0 {
			nonzero++
			runoff.Add(&runoff, kg.SetInt64(stock.Kg))
		}
	}
	for _, stock := range state.Clouds {
		liquid.Add(&liquid, kg.SetInt64(stock.LiquidKg))
		ice.Add(&ice, kg.SetInt64(stock.IceKg))
	}
	return V3ClockStockWitness{NonzeroRunoffStores: nonzero, RunoffKg: runoff.String(),
		CloudLiquidKg: liquid.String(), CloudIceKg: ice.String()}
}

func v3ClockDay(state cloudfallout.State, receipt model.DayReceipt, cut chronos.PrefixAnchor) (V3ClockDay, error) {
	hash, err := hashV3FalloutState(state)
	if err != nil || hash != receipt.StateSHA256 || state.Core.Day != int64(receipt.Day) {
		return V3ClockDay{}, fmt.Errorf("earth clock: D%d state is not the named native receipt", receipt.Day)
	}
	elapsed, err := v3ClockElapsed(receipt.Day)
	if err != nil {
		return V3ClockDay{}, err
	}
	body, err := json.Marshal(receipt)
	if err != nil {
		return V3ClockDay{}, err
	}
	return V3ClockDay{Day: receipt.Day, EpochID: lgmOpeningEpoch, ElapsedUS: elapsed,
		StateSHA256: hash, Cut: cut, Receipt: receipt, ReceiptSHA256: v2Digest(body), Carries: v3ClockCarryWitness(state),
		Process: v3ClockProcessAt(receipt.Day), Stocks: v3ClockStockTotals(state)}, nil
}

func v3ClockCarryWitness(state cloudfallout.State) V3ClockCarries {
	witness := V3ClockCarries{Denominators: v3ClockCarryUnits}
	digest := sha256.New()
	out := bufio.NewWriter(digest)
	w := v3StateWriter{target: out}
	w.label("origin.earth.stable-clock-carries/1")
	w.words(int64(len(state.Core.Dry)))
	for _, dry := range state.Core.Dry {
		if dry.Heat.Air.RemJ != 0 || dry.Heat.Land.RemJ != 0 || dry.Heat.FixedIce.RemJ != 0 {
			witness.NonzeroDryHeat++
		}
		w.words(dry.Heat.Air.RemJ, dry.Heat.Land.RemJ, dry.Heat.FixedIce.RemJ)
		carry := dry.Water.Carry
		if carry.PrecipRem != 0 || carry.SnowfallRem != 0 || carry.EvapRem != 0 {
			witness.NonzeroDryWater++
		}
		w.words(carry.PrecipRem, carry.SnowfallRem, carry.EvapRem)
	}
	w.words(int64(len(state.Core.Wet.PressureRemainderKg)))
	for _, face := range state.Core.Wet.PressureRemainderKg {
		if face != 0 {
			witness.NonzeroWetPressure++
		}
		w.words(int64(math.Float64bits(face)))
	}
	w.words(int64(len(state.Core.Ice)))
	for _, ice := range state.Core.Ice {
		if ice.SMBRem != 0 {
			witness.NonzeroFixedIceSMB++
		}
		w.words(ice.SMBRem)
	}
	w.words(int64(len(state.Carry)))
	for _, cloud := range state.Carry {
		if cloud.Liquid.Shift != 0 {
			witness.NonzeroCloudLiquid++
		}
		if cloud.Ice.Shift != 0 {
			witness.NonzeroCloudIce++
		}
		witness.MaxCloudLiquidShift = max(witness.MaxCloudLiquidShift, cloud.Liquid.Shift)
		witness.MaxCloudIceShift = max(witness.MaxCloudIceShift, cloud.Ice.Shift)
		w.words(int64(cloud.Liquid.Shift), int64(cloud.Ice.Shift))
		w.label(cloud.Liquid.NumeratorHex)
		w.label(cloud.Ice.NumeratorHex)
	}
	out.Flush()
	witness.SHA256 = hex.EncodeToString(digest.Sum(nil))
	return witness
}
