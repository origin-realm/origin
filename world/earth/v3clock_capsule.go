package earth

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"

	"github.com/origin-realm/origin/world/earth/heat/dynamicsea"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/v3/cloudc"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/cloud"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

const v3ClockCapsuleSchema = "origin.earth.stable-clock/1"
const v3ClockCapsuleSchemaV2 = "origin.earth.stable-clock/2"
const v3ClockBasis = "temporary-lgm-opening/1-legacy-365-day-offset"
const v3ClockBasisV2 = "lgm-opening/2-legacy-365-day-offset"
const v3ClockDayUS = model.SecondsPerDay * 1_000_000
const v3ClockPinnedOpeningV2 = "52f06887c9f98b49d25636940bd9d1d317466893af8e6fb3b787a426f93a70c9"

// These are the checkpoint's accepted wire identities. Whether this build
// actually supports an opening is decided by the native LGM reader.
type v3ClockOpeningVersion struct {
	openingSchema, ledgerSchema, capsuleSchema, basis string
}

var v3ClockOpeningV1 = v3ClockOpeningVersion{
	openingSchema: "origin.earth.lgm-opening/1", ledgerSchema: "origin.earth.lgm-opening-ledger/1",
	capsuleSchema: v3ClockCapsuleSchema, basis: v3ClockBasis,
}
var v3ClockOpeningV2 = v3ClockOpeningVersion{
	openingSchema: "origin.earth.lgm-opening/2", ledgerSchema: "origin.earth.lgm-opening-ledger/2",
	capsuleSchema: v3ClockCapsuleSchemaV2, basis: v3ClockBasisV2,
}

func (v v3ClockOpeningVersion) checkPins(initialSHA, drainageSHA string) error {
	if v == v3ClockOpeningV2 && (initialSHA != v3ClockPinnedOpeningV2 || drainageSHA != v3StableIceDrainageManifestSHA256) {
		return fmt.Errorf("earth clock: LGM opening/2 requires the locked opening and ice drainage manifests")
	}
	return nil
}

type V3ClockCarryBasis struct {
	DryWater        int64  `json:"dry_water_denominator"`
	FixedIceSMB     int64  `json:"fixed_ice_smb_denominator"`
	WetPressure     string `json:"wet_pressure_denominator"`
	CloudFallout    string `json:"cloud_fallout_denominator"`
	EnergyRemainder string `json:"energy_remainder_basis"`
}

var v3ClockCarryUnits = V3ClockCarryBasis{
	DryWater: 1_000_000_000, FixedIceSMB: water.SMBRelaxationDays,
	WetPressure:     "exact binary64 fraction of a kilogram",
	CloudFallout:    "2^Shift; phase-specific dyadic fraction of a kilogram",
	EnergyRemainder: "whole joules; each dry cell's area is its divisor",
}

type v3ClockBinding struct {
	Grid             string             `json:"grid"`
	GridSHA          string             `json:"grid_sha256"`
	Material         v3MaterialIdentity `json:"material"`
	BirthMaterialSHA string             `json:"birth_material_sha256"`
	SolarSHA         string             `json:"solar_sha256"`
	DrainageSHA      string             `json:"static_drainage_manifest_sha256"`
	Recipe           string             `json:"recipe"`
	OperatorRevision string             `json:"operator_revision"`
	PhysicsSHA       string             `json:"physics_sha256"`
	InitialStateSHA  string             `json:"initial_state_sha256"`
	OpeningLedgerSHA string             `json:"opening_ledger_sha256"`
	CarryBasis       V3ClockCarryBasis  `json:"carry_basis"`
	OpeningSchema    string             `json:"opening_schema,omitempty"`
	LedgerSchema     string             `json:"opening_ledger_schema,omitempty"`
}

// A v1 binding carries neither schema key. Only the v2 writer emits them;
// the decoder also checks both fields against the actual capsule version.
func (b v3ClockBinding) openingVersion() v3ClockOpeningVersion {
	if b.OpeningSchema == v3ClockOpeningV2.openingSchema {
		return v3ClockOpeningV2
	}
	return v3ClockOpeningV1
}

type v3ClockBook struct {
	SHA256 string `json:"sha256"`
	Bytes  []byte `json:"bytes"`
}

type v3ClockBooks struct {
	Aion    v3ClockBook `json:"aion"`
	World   v3ClockBook `json:"world"`
	Moments v3ClockBook `json:"moments"`
}

type v3ClockCapsule struct {
	Schema      string            `json:"schema"`
	EpochID     string            `json:"epoch_id"`
	ElapsedUS   string            `json:"t_us"`
	ClockBasis  string            `json:"clock_basis"`
	PhysicalDay int               `json:"physical_day"`
	Process     V3ClockProcessCut `json:"process_cut"`
	Binding     v3ClockBinding    `json:"binding"`
	Native      native.History    `json:"native"`
	Books       v3ClockBooks      `json:"books"`
	State       v3ClockState      `json:"state"`
}

// These five detached fields, including zeros, are normally optional in
// historical JSON. Conversion fails to compile if NodeStock fields change.
type v3ClockWetNode struct {
	Column                dynamicsea.Column
	FloatingSnowKg        int64
	FloatingSnowSensibleJ model.WideJ
	IcebergKg             int64
	IcebergSensibleJ      model.WideJ
	DetachedSnowKg        int64
	DetachedSnowSensibleJ model.WideJ
	DetachedProvedKg      int64
	DetachedPatchLo       int64
	DetachedPatchHi       int64
}

type v3ClockWetState struct {
	Scheme, GraphSHA256, RouteSHA256 string
	Nodes                            []v3ClockWetNode
	PressureRemainderKg              []float64
}

type v3ClockCoreState struct {
	Day                             int64
	RunoffSHA256, IceSupportsSHA256 string
	Dry                             []v3.DryCell
	Wet                             v3ClockWetState
	Runoff                          []runoff.Liquid
	Ice                             []water.IceSupportStockV3
}

type v3ClockState struct {
	Identity cloudfallout.Identity
	Core     v3ClockCoreState
	Clouds   []cloudc.Inventory
	Carry    []cloud.FalloutCarryV3
}

func encodeV3ClockState(state cloudfallout.State) v3ClockState {
	c, w := state.Core, state.Core.Wet
	nodes := make([]v3ClockWetNode, len(w.Nodes))
	for i, node := range w.Nodes {
		nodes[i] = v3ClockWetNode(node)
	}
	return v3ClockState{Identity: state.Identity, Clouds: state.Clouds, Carry: state.Carry,
		Core: v3ClockCoreState{Day: c.Day, RunoffSHA256: c.RunoffSHA256, IceSupportsSHA256: c.IceSupportsSHA256,
			Dry: c.Dry, Runoff: c.Runoff, Ice: c.Ice,
			Wet: v3ClockWetState{Scheme: w.Scheme, GraphSHA256: w.GraphSHA256, RouteSHA256: w.RouteSHA256,
				Nodes: nodes, PressureRemainderKg: w.PressureRemainderKg}}}
}

func (state v3ClockState) physical() cloudfallout.State {
	c, w := state.Core, state.Core.Wet
	nodes := make([]wetstep.NodeStock, len(w.Nodes))
	for i, node := range w.Nodes {
		nodes[i] = wetstep.NodeStock(node)
	}
	return cloudfallout.State{Identity: state.Identity, Clouds: state.Clouds, Carry: state.Carry,
		Core: v3.State{Day: c.Day, RunoffSHA256: c.RunoffSHA256, IceSupportsSHA256: c.IceSupportsSHA256,
			Dry: c.Dry, Runoff: c.Runoff, Ice: c.Ice,
			Wet: wetstep.State{Scheme: w.Scheme, GraphSHA256: w.GraphSHA256, RouteSHA256: w.RouteSHA256,
				Nodes: nodes, PressureRemainderKg: w.PressureRemainderKg}}}
}

func v3ClockElapsed(day int) (string, error) {
	if day < 0 || int64(day) > math.MaxInt64/v3ClockDayUS {
		return "", fmt.Errorf("earth clock: physical day out of microsecond range")
	}
	return strconv.FormatInt(int64(day)*v3ClockDayUS, 10), nil
}

func decodeV3ClockCapsule(body []byte) (v3ClockCapsule, cloudfallout.State, error) {
	var capsule v3ClockCapsule
	if err := json.Unmarshal(body, &capsule); err != nil {
		return capsule, cloudfallout.State{}, fmt.Errorf("earth clock: decode capsule: %w", err)
	}
	if capsule.Schema != v3ClockCapsuleSchema && capsule.Schema != v3ClockCapsuleSchemaV2 {
		return capsule, cloudfallout.State{}, fmt.Errorf("earth clock: unsupported capsule schema %q; expected %s or %s", capsule.Schema, v3ClockCapsuleSchema, v3ClockCapsuleSchemaV2)
	}
	// Canonical round-trip also rejects unknown or duplicate keys and missing
	// fields, including numerically-zero carries and wet detached-snow slots.
	canonical, err := json.Marshal(capsule)
	if err != nil || !bytes.Equal(body, canonical) {
		return capsule, cloudfallout.State{}, fmt.Errorf("earth clock: capsule is not the exact complete canonical shape")
	}
	version := capsule.Binding.openingVersion()
	if capsule.Schema != version.capsuleSchema || capsule.ClockBasis != version.basis {
		return capsule, cloudfallout.State{}, fmt.Errorf("earth clock: capsule schema, opening version and clock basis do not match")
	}
	if version == v3ClockOpeningV2 {
		if capsule.Binding.LedgerSchema != version.ledgerSchema || capsule.Binding.Recipe != V3StableDrainageNumericsRecipe ||
			capsule.Binding.OperatorRevision != v3StableDrainageNumericsRevision {
			return capsule, cloudfallout.State{}, fmt.Errorf("earth clock: wrong LGM opening/2 ledger schema or physical recipe")
		}
		if err := version.checkPins(capsule.Binding.InitialStateSHA, capsule.Binding.DrainageSHA); err != nil {
			return capsule, cloudfallout.State{}, err
		}
	} else if capsule.Binding.OpeningSchema != "" || capsule.Binding.LedgerSchema != "" {
		return capsule, cloudfallout.State{}, fmt.Errorf("earth clock: legacy capsule cannot carry different opening schema claims")
	}
	day := capsule.PhysicalDay
	elapsed, err := v3ClockElapsed(day)
	if err != nil || day == 0 || day > v3ALimitDays || capsule.EpochID != lgmOpeningEpoch ||
		capsule.ElapsedUS != elapsed || capsule.State.Core.Day != int64(day) {
		return capsule, cloudfallout.State{}, fmt.Errorf("earth clock: wrong epoch, day or daily microsecond offset")
	}
	if capsule.Process != v3ClockProcessAt(day) {
		return capsule, cloudfallout.State{}, fmt.Errorf("earth clock: unsupported process position or hourly settlement claim")
	}
	h := capsule.Native
	if h.Initial.Day != 0 || len(h.Days) != day || len(h.Cuts) != day+1 || h.Head != h.Cuts[day] {
		return capsule, cloudfallout.State{}, fmt.Errorf("earth clock: capsule does not end at its named native ACK")
	}
	for i, receipt := range h.Days {
		if receipt.Day != i+1 || !v3CValidBD0(receipt.StateSHA256) {
			return capsule, cloudfallout.State{}, fmt.Errorf("earth clock: missing or invalid compact receipt for D%d", i+1)
		}
	}
	for _, book := range []v3ClockBook{capsule.Books.Aion, capsule.Books.World, capsule.Books.Moments} {
		if len(book.Bytes) == 0 || v2Digest(book.Bytes) != book.SHA256 {
			return capsule, cloudfallout.State{}, fmt.Errorf("earth clock: native book differs from its capsule digest")
		}
	}
	state := capsule.State.physical()
	hash, err := hashV3FalloutState(state)
	if err != nil || hash != h.Days[day-1].StateSHA256 {
		return capsule, cloudfallout.State{}, fmt.Errorf("earth clock: complete physical state differs from the native receipt")
	}
	return capsule, state, nil
}
