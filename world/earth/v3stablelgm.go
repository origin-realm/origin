package earth

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"os"
	"slices"

	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/heat/dynamicsea"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/free_surface"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/water"
)

const (
	lgmOpeningFile       = "opening-lgm.json"
	lgmOpeningLedgerFile = "opening-lgm-ledger.json"
	lgmOpeningSchemaV1   = "origin.earth.lgm-opening/1"
	lgmOpeningSchemaV2   = "origin.earth.lgm-opening/2"
	lgmOpeningEpoch      = "genesis-pmip4-lgm-21ka-v1"
	lgmOpeningGrid       = "5deg-south-to-north-east-from-zero"
	lgmOpeningCells      = 36 * 72
	lgmOpeningLimit      = 64 << 20
)

type lgmOpening struct {
	Schema      string                     `json:"schema"`
	Profile     string                     `json:"profile"`
	Calendar    string                     `json:"calendar"`
	Grid        string                     `json:"grid"`
	MaterialSHA string                     `json:"material_sha256"`
	Source      map[string]json.RawMessage `json:"source"`
	Cells       []lgmOpeningCell           `json:"cells"`
}

type lgmOpeningCell struct {
	Cell          *int            `json:"cell"`
	AirMK         *int32          `json:"air_mk"`
	SeaMK         *int32          `json:"sea_mk"`
	SeaIceKg      *int64          `json:"sea_ice_kg"`
	BareSnowKg    *int64          `json:"bare_snow_kg"`
	GroundedSnow  *int64          `json:"grounded_snow_kg"`
	ShelfSnow     *int64          `json:"shelf_snow_kg"`
	SoilKg        *int64          `json:"soil_liquid_kg"`
	GroundedIceKg *int64          `json:"grounded_ice_kg"`
	Provenance    json.RawMessage `json:"provenance"`
}

func readLGMOpening(path, materialSHA string) ([]byte, *lgmOpening, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("earth LGM: open D0 material: %w", err)
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, lgmOpeningLimit+1))
	if err != nil {
		return nil, nil, fmt.Errorf("earth LGM: read D0 material: %w", err)
	}
	if len(raw) > lgmOpeningLimit {
		return nil, nil, fmt.Errorf("earth LGM: D0 material exceeds %d bytes", lgmOpeningLimit)
	}
	opening, err := decodeLGMOpening(raw, materialSHA)
	if err != nil {
		return nil, nil, err
	}
	return raw, opening, nil
}

func decodeLGMOpening(raw []byte, materialSHA string) (*lgmOpening, error) {
	var opening lgmOpening
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&opening); err != nil {
		return nil, fmt.Errorf("earth LGM: decode D0 material: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return nil, fmt.Errorf("earth LGM: expected exactly one D0 material object")
	}
	if opening.Schema != lgmOpeningSchemaV1 && opening.Schema != lgmOpeningSchemaV2 {
		return nil, fmt.Errorf("earth LGM: unsupported D0 material schema %q", opening.Schema)
	}
	if opening.Profile != lgmOpeningEpoch || opening.Calendar != "365_day" || opening.Grid != lgmOpeningGrid ||
		!v3CValidBD0(materialSHA) || opening.MaterialSHA != materialSHA || len(opening.Source) == 0 || len(opening.Cells) != lgmOpeningCells {
		return nil, fmt.Errorf("earth LGM: opening profile, calendar, grid, materials, provenance or cell count do not match")
	}
	for i, cell := range opening.Cells {
		if cell.Cell == nil || *cell.Cell != i || cell.AirMK != nil && (*cell.AirMK < 173_150 || *cell.AirMK > 338_150) || cell.SeaMK != nil && *cell.SeaMK <= 0 {
			return nil, fmt.Errorf("earth LGM: cell %d has wrong index or unsupported Kelvin temperature", i)
		}
		for _, kg := range []*int64{cell.SeaIceKg, cell.BareSnowKg, cell.GroundedSnow, cell.ShelfSnow, cell.SoilKg, cell.GroundedIceKg} {
			if kg != nil && *kg < 0 {
				return nil, fmt.Errorf("earth LGM: cell %d contains negative mass", i)
			}
		}
	}
	return &opening, nil
}

// applyLGMOpening changes only authentic physical D0 owners. A grounded
// ice-sheet reconstruction has no flow law in this engine: keep its mass
// and enthalpy as a separate immutable inventory, not as 10-year SMB.
func applyLGMOpening(core *v3Clock, thermal *heat.V3BThermal, opening *lgmOpening, bSHA string) (*lgmOpeningLedger, error) {
	m := core.materials
	grid := m.input.Grid
	before := core.initial
	n := len(grid.Cells)
	if n != lgmOpeningCells || len(opening.Cells) != n || len(before.Dry) != n || len(core.birthColumns) != n ||
		grid.Rows != 36 || grid.Cols != 72 || core.receipt.Day != 0 {
		return nil, fmt.Errorf("earth LGM: opening needs the complete paired five-degree D0")
	}
	after := before
	after.Dry = slices.Clone(before.Dry)
	after.Ice = slices.Clone(before.Ice)
	wetNodes := slices.Clone(before.Wet.Nodes)
	wetSupports := m.topology.Nodes()
	ledger := &lgmOpeningLedger{BaseStateSHA: core.genesis.StateSHA256, InheritedBD0: bSHA, Cells: make([]lgmCellLedger, n)}
	iceArea := make([][2]int64, n)
	seaIce := make([]int64, n)
	for _, s := range m.ice.Supports {
		iceArea[s.Cell][s.Kind-water.GroundedIceSupport] += s.AreaM2
	}
	for _, s := range wetSupports {
		if s.Class == wetstep.CertifiedOpen {
			ledger.Cells[s.Cell].CertifiedOpenM2 += s.AreaM2
		}
	}
	for i, b := range opening.Cells {
		cell := grid.Cells[i]
		d := &after.Dry[i]
		row := &ledger.Cells[i]
		row.Cell = i
		row.BareM2 = cell.BareLandAreaM2()
		row.GroundedM2, row.ShelfM2 = iceArea[i][0], iceArea[i][1]
		row.SeaMK = b.SeaMK
		if row.GroundedM2 != cell.LandIceM2 || row.ShelfM2 != cell.NonLandIceM2 {
			return nil, fmt.Errorf("earth LGM: fixed ice support differs from the joint mask at cell %d", i)
		}
		if b.AirMK != nil {
			afterAir, err := lgmAirEnergy(cell.AreaM2, core.birthColumns[i], *b.AirMK)
			if err != nil {
				return nil, err
			}
			oldJ, err := model.WideJFromEnergy(d.Heat.Air, cell.AreaM2)
			if err != nil {
				return nil, err
			}
			newJ, err := model.WideJFromEnergy(afterAir, cell.AreaM2)
			if err != nil {
				return nil, err
			}
			row.heat.air.Sub(newJ.BigInt(), oldJ.BigInt())
			d.Heat.Air = afterAir
			row.AirMK = *b.AirMK
		} else {
			old, _, err := thermal.DiagnoseDryV3(cell, d.Heat.Model())
			if err != nil {
				return nil, err
			}
			row.AirMK = old.AirMK
		}
		row.SolidsMK = min(row.AirMK, dynamicsea.ReferenceMK)
		capacity, err := water.DrySoilCapacityV3(row.BareM2)
		if err != nil {
			return nil, err
		}
		row.Soil = lgmProjectMass(b.SoilKg, d.Water.SoilLiquidKg, capacity)
		d.Water.SoilLiquidKg = row.Soil.AcceptedKg
		row.SeaIce = lgmProjectMass(b.SeaIceKg, 0, row.CertifiedOpenM2*v3StableSeaIceLimitKgM2)
		seaIce[i] = row.SeaIce.AcceptedKg
		row.BareSnow = lgmProjectMass(b.BareSnowKg, 0, supportedSolidLimit(row.BareM2))
		row.GroundedSnow = lgmProjectMass(b.GroundedSnow, 0, supportedSolidLimit(row.GroundedM2))
		row.ShelfSnow = lgmProjectMass(b.ShelfSnow, 0, supportedSolidLimit(row.ShelfM2))
		row.FixedGrounded = lgmProjectMass(b.GroundedIceKg, 0, supportedSolidLimit(row.GroundedM2))
		d.Water.Snow, err = lgmSnow(row.BareSnow.AcceptedKg, row.SolidsMK, &row.heat)
		if err != nil {
			return nil, err
		}
		fixedCold, err := dynamicsea.IceSensibleAtMK(row.FixedGrounded.AcceptedKg, int64(row.SolidsMK))
		if err != nil {
			return nil, err
		}
		row.heat.fixedCold.Set(fixedCold.BigInt())
		row.heat.fixedPhase.Set(lgmFusion(row.FixedGrounded.AcceptedKg))
	}
	covered := make([][2]int64, n)
	allocated := make([][2]int64, n)
	for i, s := range m.ice.Supports {
		row := &ledger.Cells[s.Cell]
		group := s.Kind - water.GroundedIceSupport
		requested := [2]int64{row.GroundedSnow.AcceptedKg, row.ShelfSnow.AcceptedKg}[group]
		if requested == 0 {
			continue
		}
		covered[s.Cell][group] += s.AreaM2
		through := lgmAreaPrefix(requested, covered[s.Cell][group], iceArea[s.Cell][group])
		kg := through - allocated[s.Cell][group]
		allocated[s.Cell][group] = through
		stock := &after.Ice[i]
		var err error
		stock.Snow, err = lgmSnow(kg, row.SolidsMK, &row.heat)
		if err != nil {
			return nil, err
		}
		stock.OpeningSnowKg, stock.PersistentSnowKg = kg, kg
	}
	iceByNode, err := warmIceByArea(wetSupports, seaIce)
	if err != nil {
		return nil, err
	}
	for i, s := range wetSupports {
		if s.Class != wetstep.CertifiedOpen {
			continue
		}
		if err := applyLGMWet(&wetNodes[i].Column, opening.Cells[s.Cell].SeaMK, iceByNode[i], s, opening.Schema, &ledger.Cells[s.Cell]); err != nil {
			return nil, fmt.Errorf("earth LGM: wet node %d: %w", i, err)
		}
		cover := wetstep.ModeledCoverNumerator900(s, wetNodes[i].Column.IceKg)
		ledger.Cells[s.Cell].SeaIceCoverM2X900 += cover
		ledger.Cells[s.Cell].OpenWaterM2X900 += s.AreaM2*900 - cover
	}
	after.Wet, err = m.wet.InitialState(wetNodes)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(after.Wet.PressureRemainderKg, before.Wet.PressureRemainderKg) {
		return nil, fmt.Errorf("earth LGM: opening changed wet carry")
	}
	ledger.PhysicalStateSHA = hashV3State(after)
	budget, err := ledger.reconcile(core.genesis.Budget)
	if err != nil {
		return nil, err
	}
	core.initial, core.current = after, after
	core.genesis = model.DayReceipt{StateSHA256: ledger.PhysicalStateSHA, Budget: budget}
	core.receipt = core.genesis
	return ledger, nil
}

// The B dry mass has an exact rational representation. Use it directly at
// the requested integer mK; no FMA, float accumulation or platform rounding.
func lgmAirEnergy(area int64, column v3BBirthColumn, mk int32) (model.Energy, error) {
	var j, term big.Int
	j.Mul(j.SetInt64(column.DryMassWholeKg), term.SetInt64(v3BDryMassDenominator))
	j.Add(&j, term.SetInt64(int64(column.DryMassRemainder)))
	j.Mul(&j, term.SetInt64(1004*int64(mk)))
	j.Quo(&j, term.SetInt64(1000*v3BDryMassDenominator))
	wide, err := model.WideJFromBig(&j)
	if err != nil {
		return model.Energy{}, err
	}
	return model.EnergyFromWideJ(wide, area)
}

func lgmAreaPrefix(mass, area, totalArea int64) int64 {
	var exact, term big.Int
	exact.Mul(exact.SetInt64(mass), term.SetInt64(area))
	return exact.Quo(&exact, term.SetInt64(totalArea)).Int64()
}

func lgmFusion(mass int64) *big.Int {
	return new(big.Int).Mul(big.NewInt(mass), big.NewInt(-model.FusionJPerKg))
}

func lgmSnow(mass int64, mk int32, heat *lgmHeat) (water.IceSupportParcel, error) {
	cold, err := dynamicsea.IceSensibleAtMK(mass, int64(mk))
	if err != nil {
		return water.IceSupportParcel{}, err
	}
	heat.snowCold.Add(&heat.snowCold, cold.BigInt())
	heat.snowPhase.Add(&heat.snowPhase, lgmFusion(mass))
	return water.IceSupportParcel{Kg: mass, ColdJ: cold}, nil
}

func applyLGMWet(column *dynamicsea.Column, sourceMK *int32, ice int64, support wetstep.Support, schema string, row *lgmCellLedger) error {
	if sourceMK == nil && ice == 0 {
		return nil
	}
	if column.IceKg != 0 || column.LiquidKg <= ice || column.IceSensibleJ != (model.WideJ{}) {
		return fmt.Errorf("not a fresh mixed layer or not enough opening liquid for sea ice")
	}
	area := support.AreaM2
	var mk int64 = wetstep.SalineFreezingMK
	if sourceMK != nil {
		row.SeaMKAppliedAreaM2 += area
		switch {
		case ice == 0:
			mk = max(mk, int64(*sourceMK))
		case schema == lgmOpeningSchemaV2:
			// Tos already includes water under ice. Keep the source warmth
			// unless it cannot reach freezing at full cover at <= 1 mK/kg.
			// Certified Earth areas fit the 900 scale; bound the delta before adding it.
			kgToFullCover := area*900 - wetstep.ModeledCoverNumerator900(support, ice)
			mk += min(max(int64(*sourceMK)-mk, 0), kgToFullCover)
		}
		if mk == wetstep.SalineFreezingMK && mk != int64(*sourceMK) {
			row.SeaMKAdjustedAreaM2 += area
		}
	}
	if ice > 0 {
		row.SeaIceBearingAreaM2 += area
	}
	oldJ := column.LiquidSensibleJ.BigInt()
	column.LiquidKg -= ice
	column.IceKg = ice
	row.SeaLiquidDeltaKg -= ice
	var err error
	column.LiquidSensibleJ, err = freesurface.SensibleAtTemperature(column.LiquidKg, mk)
	if err != nil {
		return err
	}
	if ice != 0 {
		column.IceSensibleJ, err = dynamicsea.IceSensibleAtMK(ice, wetstep.SalineFreezingMK)
		if err != nil {
			return err
		}
	}
	var delta big.Int
	requestedJ := oldJ
	if sourceMK != nil {
		// Compare the requested and compatible temperatures at the same
		// final liquid mass. Latent/solid sensible remain separate postings.
		requested, err := freesurface.SensibleAtTemperature(column.LiquidKg, int64(*sourceMK))
		if err != nil {
			return err
		}
		requestedJ = requested.BigInt()
	}
	row.heat.wetSource.Add(&row.heat.wetSource, delta.Sub(requestedJ, oldJ))
	row.heat.wetCompatibility.Add(&row.heat.wetCompatibility, delta.Sub(column.LiquidSensibleJ.BigInt(), requestedJ))
	row.heat.seaCold.Add(&row.heat.seaCold, column.IceSensibleJ.BigInt())
	row.heat.seaPhase.Add(&row.heat.seaPhase, lgmFusion(ice))
	return nil
}
