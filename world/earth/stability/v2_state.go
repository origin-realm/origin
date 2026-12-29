package stability

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
)

var v2Pools = []string{"land-smb", "shelf-smb", "iceberg", "land-ice-snow"}

// NewV2 observes the complete version-1 V2 codec, not only its V1 Physical
// prefix. Its additional fixed domains are declared before the first result.
func NewV2(layout model.Grid, initial []model.V2CellState, forcing func(int, int) model.Forcing, config Config) (*Observer, error) {
	if len(initial) != len(layout.Cells) {
		return nil, errors.New("stability: V2 initial fields do not cover the grid")
	}
	if binary.Size(model.V2CellState{}) != 328 {
		return nil, errors.New("stability: V2 persistent schema changed without a diagnostic codec update")
	}
	base, ice := make([]model.CellState, len(initial)), make([]model.V2IceState, len(initial))
	for i, state := range initial {
		base[i], ice[i] = state.Physical, state.Ice
	}
	for pool, name := range v2Pools {
		area, mass := make([]int64, len(initial)), make([]int64, len(initial))
		for i, state := range initial {
			cell := layout.Cells[i]
			switch pool {
			case 0:
				area[i], mass[i] = cell.LandAreaM2()-cell.BareLandAreaM2(), state.Ice.LandSMB.MassKg
			case 1:
				area[i], mass[i] = cell.NonLandIceM2, state.Ice.ShelfSMB.MassKg
			case 2:
				area[i], mass[i] = cell.OceanAreaM2()-cell.NonLandIceM2, state.Ice.Iceberg.MassKg
			case 3:
				area[i], mass[i] = cell.LandAreaM2()-cell.BareLandAreaM2(), state.Ice.LandIceSnowKg
			}
		}
		config.ExtraPools = append(config.ExtraPools, ExtraPool{Name: name, Kind: "water", AreaM2: area, Initial: mass, LatentJPerKg: -model.FusionJPerKg, DiagnosticOnly: pool == 3})
	}
	o, err := New(layout, base, forcing, config)
	if err != nil {
		return nil, err
	}
	o.v2 = true
	o.lastHash = v2Digest(base, ice)
	// In V2 the two terrestrial snow pools are explicit. Their total remains
	// represented once in the world mass budget through Physical.Water.SnowKg.
	o.metrics[6].name = "bare-land-snow"
	for i, cell := range layout.Cells {
		o.metrics[6].area[i] = cell.BareLandAreaM2()
	}
	return o, nil
}

type V2Day struct {
	Evidence      Day
	Before, After []model.V2CellState
}

func (o *Observer) ObserveV2(input V2Day) error {
	day := input.Evidence
	day.Before, day.After = make([]model.CellState, len(input.Before)), make([]model.CellState, len(input.After))
	day.BeforeIce, day.AfterIce = make([]model.V2IceState, len(input.Before)), make([]model.V2IceState, len(input.After))
	for i, state := range input.Before {
		day.Before[i], day.BeforeIce[i] = state.Physical, state.Ice
	}
	for i, state := range input.After {
		day.After[i], day.AfterIce[i] = state.Physical, state.Ice
	}
	return o.Observe(day)
}

func (o *Observer) digest(base []model.CellState, ice []model.V2IceState) string {
	if o.v2 {
		return v2Digest(base, ice)
	}
	return stateDigest(base)
}

func v2Digest(base []model.CellState, ice []model.V2IceState) string {
	if len(base) != len(ice) {
		return ""
	}
	digest := sha256.New()
	digest.Write([]byte("ORIGIN-EARTH-STATE-V2\x00"))
	var prefix [12]byte
	binary.LittleEndian.PutUint32(prefix[:4], 1)
	binary.LittleEndian.PutUint64(prefix[4:], uint64(len(base)))
	digest.Write(prefix[:])
	var encoded [328]byte
	for i, state := range base {
		w, h, c := state.Water, state.Heat, ice[i]
		words := []int64{h.Air.Jm2, h.Air.RemJ, h.Land.Jm2, h.Land.RemJ, h.Ice.Jm2, h.Ice.RemJ, h.Sea.Jm2, h.Sea.RemJ, w.VaporKg, w.SnowKg, w.NonLandSnowKg, w.LandLiquidKg, w.OceanLiquidKg, w.SeaIceKg, w.PrecipRem, w.SnowfallRem, w.EvapRem, state.Flora.LiveKgC, state.Flora.DetritusKgC,
			c.LandIceSnowKg, c.BareSnowSensible.Jm2, c.BareSnowSensible.RemJ, c.LandIceSnowSensible.Jm2, c.LandIceSnowSensible.RemJ, c.NonLandSnowSensible.Jm2, c.NonLandSnowSensible.RemJ, c.LandSMB.MassKg, c.LandSMB.Sensible.Jm2, c.LandSMB.Sensible.RemJ, c.ShelfSMB.MassKg, c.ShelfSMB.Sensible.Jm2, c.ShelfSMB.Sensible.RemJ, c.Iceberg.MassKg, c.Iceberg.Sensible.Jm2, c.Iceberg.Sensible.RemJ, c.LandSMBRem, c.ShelfSMBRem, c.LandOpeningSnowKg, c.LandPersistentSnowKg, c.ShelfOpeningSnowKg, c.ShelfPersistentSnowKg}
		for word, value := range words {
			binary.LittleEndian.PutUint64(encoded[word*8:], uint64(value))
		}
		digest.Write(encoded[:])
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func isV2Pool(name string) bool {
	for _, pool := range v2Pools {
		if name == pool {
			return true
		}
	}
	return false
}

func (o *Observer) populateV2Pools(day *Day) {
	values := make(map[string][]int64, len(day.ExtraPools)+4)
	for key, value := range day.ExtraPools {
		values[key] = value
	}
	for pool, name := range v2Pools {
		mass := make([]int64, len(day.AfterIce))
		for i, ice := range day.AfterIce {
			switch pool {
			case 0:
				mass[i] = ice.LandSMB.MassKg
			case 1:
				mass[i] = ice.ShelfSMB.MassKg
			case 2:
				mass[i] = ice.Iceberg.MassKg
			case 3:
				mass[i] = ice.LandIceSnowKg
			}
		}
		values[name] = mass
	}
	day.ExtraPools = values
}

func coldPools(ice model.V2IceState) [6]model.Energy {
	return [6]model.Energy{ice.BareSnowSensible, ice.LandIceSnowSensible, ice.NonLandSnowSensible, ice.LandSMB.Sensible, ice.ShelfSMB.Sensible, ice.Iceberg.Sensible}
}

func (o *Observer) inspectCold(day Day) []Check {
	checks := make(map[string]Check)
	year, doy, _, _ := dateOf(day.Receipt.Day)
	check := func(name string, valid bool, cell int) {
		v := 0.0
		if !valid {
			v = 1
		}
		put(checks, Check{Name: "daily.cold." + name, Unit: "violations", Scope: "all-days", Value: v, Relation: "equal", Passed: valid, Year: year, Day: doy, Row: o.layout.Cells[cell].Row, Col: o.layout.Cells[cell].Col})
	}
	for cell, geometry := range o.layout.Cells {
		before, after, trace := day.BeforeIce[cell], day.AfterIce[cell], day.Trace[cell]
		area := geometry.AreaM2
		check("explicit-state", trace.Emitted.HasIce, cell)
		check("snow-split", after.LandIceSnowKg >= 0 && after.LandIceSnowKg <= day.After[cell].Water.SnowKg, cell)
		check("bookkeeping", after.LandSMBRem >= 0 && after.LandSMBRem < 3650 && after.ShelfSMBRem >= 0 && after.ShelfSMBRem < 3650 && after.LandOpeningSnowKg >= 0 && after.ShelfOpeningSnowKg >= 0 && after.LandPersistentSnowKg >= 0 && after.LandPersistentSnowKg <= min(after.LandOpeningSnowKg, after.LandIceSnowKg) && after.ShelfPersistentSnowKg >= 0 && after.ShelfPersistentSnowKg <= min(after.ShelfOpeningSnowKg, day.After[cell].Water.NonLandSnowKg), cell)
		masses := []int64{day.After[cell].Water.SnowKg - after.LandIceSnowKg, after.LandIceSnowKg, day.After[cell].Water.NonLandSnowKg, after.LandSMB.MassKg, after.ShelfSMB.MassKg, after.Iceberg.MassKg}
		areas := []int64{geometry.BareLandAreaM2(), geometry.LandAreaM2() - geometry.BareLandAreaM2(), geometry.NonLandIceM2, geometry.LandAreaM2() - geometry.BareLandAreaM2(), geometry.NonLandIceM2, geometry.OceanAreaM2() - geometry.NonLandIceM2}
		for pool, cold := range coldPools(after) {
			j := joules(cold, area)
			check([]string{"bare-snow", "land-ice-snow", "shelf-snow", "land-smb", "shelf-smb", "iceberg"}[pool], masses[pool] >= 0 && cold.RemJ >= 0 && cold.RemJ < area && j.Sign() <= 0 && (areas[pool] > 0 || masses[pool] == 0 && j.Sign() == 0) && (masses[pool] > 0 || j.Sign() == 0), cell)
		}
		for surface, flux := range []model.V2SnowFlux{trace.Settled.IceFlux.Bare, trace.Settled.IceFlux.Land, trace.Settled.IceFlux.Shelf} {
			oldMass, finalMass := day.Before[cell].Water.SnowKg-before.LandIceSnowKg, masses[0]
			admit := model.V2IceReservoir{}
			if surface == 1 {
				oldMass, finalMass, admit = before.LandIceSnowKg, after.LandIceSnowKg, trace.Settled.IceFlux.LandSMBIn
			}
			if surface == 2 {
				oldMass, finalMass, admit = day.Before[cell].Water.NonLandSnowKg, afterMassShelf(day, cell), trace.Settled.IceFlux.ShelfSMBIn
			}
			want := deduct(total(oldMass, flux.SnowfallKg), flux.EvapKg, flux.MeltKg, admit.MassKg)
			check([]string{"bare-snow-mass", "land-snow-mass", "shelf-snow-mass"}[surface], want.Cmp(big.NewInt(finalMass)) == 0, cell)
			oldCold, newCold := coldPools(before)[surface], coldPools(after)[surface]
			wanted := new(big.Int).Sub(joules(oldCold, area), joules(flux.EvapCold, area))
			wanted.Sub(wanted, joules(flux.MeltCold, area)).Add(wanted, joules(flux.Conduction, area)).Sub(wanted, joules(admit.Sensible, area))
			check([]string{"bare-snow-heat", "land-snow-heat", "shelf-snow-heat"}[surface], wanted.Cmp(joules(newCold, area)) == 0, cell)
		}
		for _, pool := range []struct {
			name           string
			old, final, in model.V2IceReservoir
			out            int64
			heat           model.WideJ
		}{{"land-smb", before.LandSMB, after.LandSMB, trace.Settled.IceFlux.LandSMBIn, trace.Settled.LandCalvingKg, trace.Settled.LandCalvingHeatJ}, {"shelf-smb", before.ShelfSMB, after.ShelfSMB, trace.Settled.IceFlux.ShelfSMBIn, trace.Settled.FixedNonLandCalvingKg, trace.Settled.FixedNonLandCalvingHeatJ}} {
			check(pool.name+"-mass", deduct(total(pool.old.MassKg, pool.in.MassKg), pool.out).Cmp(big.NewInt(pool.final.MassKg)) == 0, cell)
			wanted := new(big.Int).Add(joules(pool.old.Sensible, area), joules(pool.in.Sensible, area))
			wanted.Sub(wanted, wide(pool.heat))
			check(pool.name+"-heat", wanted.Cmp(joules(pool.final.Sensible, area)) == 0, cell)
		}
		f := trace.Settled.IceFlux
		for pool := 0; pool < 2; pool++ {
			oldMass, priorRem, nextRem, out, connected := before.LandSMB.MassKg, before.LandSMBRem, after.LandSMBRem, trace.Settled.LandCalvingKg, trace.WaterParams.LandCalvingConnected
			if pool == 1 {
				oldMass, priorRem, nextRem, out, connected = before.ShelfSMB.MassKg, before.ShelfSMBRem, after.ShelfSMBRem, trace.Settled.FixedNonLandCalvingKg, trace.WaterParams.ShelfCalvingConnected
			}
			wantOut, wantRem := int64(0), priorRem
			if oldMass == 0 {
				wantRem = 0
			} else if connected {
				quotient, remainder := new(big.Int), new(big.Int)
				quotient.QuoRem(total(oldMass, priorRem), big.NewInt(3650), remainder)
				if quotient.IsInt64() {
					wantOut, wantRem = quotient.Int64(), remainder.Int64()
				} else {
					wantOut = -1
				}
				if wantOut == oldMass {
					wantRem = 0
				}
			}
			check([]string{"land-smb-release-carry", "shelf-smb-release-carry"}[pool], out == wantOut && nextRem == wantRem, cell)
		}
		check("iceberg-mass", deduct(total(before.Iceberg.MassKg, trace.CalvingInKg), f.IcebergMelt.MassKg).Cmp(big.NewInt(after.Iceberg.MassKg)) == 0, cell)
		wanted := new(big.Int).Sub(joules(before.Iceberg.Sensible, area), joules(f.IcebergMelt.Sensible, area))
		wanted.Add(wanted, joules(f.IcebergWarming, area)).Add(wanted, wide(trace.CalvingInHeatJ))
		check("iceberg-heat", wanted.Cmp(joules(after.Iceberg.Sensible, area)) == 0, cell)
		local := trace.Settled.Ice
		check("settlement-local-mass", total(local.Iceberg.MassKg, trace.CalvingInKg).Cmp(big.NewInt(after.Iceberg.MassKg)) == 0, cell)
	}
	return sortedChecks(checks)
}

func afterMassShelf(day Day, cell int) int64 { return day.After[cell].Water.NonLandSnowKg }
