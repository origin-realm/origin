package earth

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
)

const v3StableRevision = "inm-v3-c-bjan-finite-four-receiver-simple-wet-d4-1"
const v3StableBergRevision = "inm-v3-c-bjan-finite-four-receiver-simple-wet-d4-snow-berg-1"
const v3StableLocalSnowRevision = "inm-v3-c-bjan-finite-four-receiver-simple-wet-d4-head-local-snow-1"
const v3StableDrainageRevision = "inm-v3-c-bjan-finite-four-receiver-simple-wet-static-drainage-local-snow-1"
const v3StableDrainageNumericsRevision = v3StableDrainageRevision + "-numerics-2"
const v3StableNumericsRevision = v3StableRevision + "-numerics-1"
const v3StableNumericsReceiptRevision = v3StableRevision + "-numerics-2"
const v3StableHeadRevision = "inm-v3-c-bjan-finite-four-receiver-simple-wet-d4-head-1"
const v3StablePondRevision = "inm-v3-c-bjan-finite-four-receiver-simple-wet-d4-pond-1"
const v3StableInputsFile = "physics-v3-c-stable.json"
const v3StableSeaIceLimitKgM2 = 20 * 917

// Each drainage archive binds its exact reviewed manifest at birth. Keep the
// D90 table readable when adding the annual second-pass table.
const v3StableDrainageManifestSHA256 = "df5231fc7320b5fab31dbb0c733e6476ffa7e5b884fb8d0b2207402e76d5d96d"
const v3StableAnnualDrainageManifestSHA256 = "1da17b635e62131ef48996dbc9f91a552dc6fabc7e752b0716f9a331c037fddb"
const v3StableIceDrainageManifestSHA256 = "28f732d909a9223833d2ac826887877e67d94e18c9f2302bd26cf4fd2df55852"

type v3StableParameters struct {
	WarmRecipe       string              `json:"alternative_opening,omitempty"`
	WarmIceSHA       string              `json:"opening_ice_sha256,omitempty"`
	WarmAirSHA       string              `json:"opening_air_january_sha256,omitempty"`
	WarmProofSHA     string              `json:"opening_certificate_sha256,omitempty"`
	InitialStateSHA  string              `json:"initial_state_sha256,omitempty"`
	DrainageSHA256   string              `json:"static_drainage_manifest_sha256,omitempty"`
	OperatorRevision string              `json:"operator_revision"`
	Atmosphere       v3FalloutParameters `json:"inherited_finite_cloud_fallout"`
	WetScheme        string              `json:"wet_scheme"`
	TerrainRouting   string              `json:"terrain_routing"`
	FlotationModel   string              `json:"flotation_model"`
	OldIcebergMotion string              `json:"old_iceberg_melt_and_motion"`
	LandingPolicy    string              `json:"landing_policy_id"`
	ExtraPolicyID    string              `json:"extra_policy_id"`
	ReceiverCodeSHA  string              `json:"receiver_code_sha256"`
	ExtraFallout     v3StableExtraPolicy `json:"extra_fallout"`
}

type v3StableExtraPolicy struct {
	BareLiquid, BareIce         bool
	GroundedLiquid, GroundedIce bool
	ShelfLiquid, ShelfIce       bool
	WetLiquid, WetIce           bool
}

func v3StableProfile(material v3MaterialIdentity, physicalBD0 string) v3StableParameters {
	return v3StableParameters{
		OperatorRevision: v3StableRevision,
		Atmosphere:       v3FalloutProfile(material, physicalBD0),
		WetScheme:        wetstep.SimpleStateScheme,
		TerrainRouting:   "source-proved-d4-one-face-per-day-unproved-water-held; no full fill-and-spill",
		FlotationModel:   "dry-917/1025-mechanical-support; detached solid retains mass-and-cold; actual local heat only",
		OldIcebergMotion: "same-certified-basin-paid-heat-and-wet-face; no birth-day drift-or-melt",
		LandingPolicy:    cloudfallout.MaterialLandingPolicy,
		ExtraPolicyID:    "old-cloud-local-receiver-first-phase-extra/1",
		ReceiverCodeSHA:  cloudfallout.MaterialReceiverCodeSHA256,
		ExtraFallout: v3StableExtraPolicy{
			BareLiquid: true, BareIce: true, GroundedLiquid: true, GroundedIce: true,
			ShelfLiquid: true, ShelfIce: true, WetLiquid: true, WetIce: true,
		},
	}
}

// Only whole recipes can be selected at birth. In particular the original
// profile must retain its exact JSON bytes across upgrades.
func v3StableRecipe(material v3MaterialIdentity, physicalBD0, revision string) (v3StableParameters, error) {
	p := v3StableProfile(material, physicalBD0)
	switch revision {
	case v3StableRevision:
	case v3StableNumericsRevision, v3StableNumericsReceiptRevision:
		p.OperatorRevision = revision
	case v3StableHeadRevision, v3StableLocalSnowRevision, v3StableBergRevision:
		if revision == v3StableBergRevision {
			p.OldIcebergMotion += "; reserve all actual paired open-snow debits first, then allow remaining backed local heat caps chronologically/1"
		}
		if revision == v3StableLocalSnowRevision || revision == v3StableBergRevision {
			p.FlotationModel += "; local saline buoyancy on isolated exposed liquid and ice, no new contact or route/1"
		}
		p.OperatorRevision = revision
		p.TerrainRouting = "bare terminal opening evaporation/1; source D4 same-layer steepest positive water-surface gradient, simultaneous shared-receiver equalisation, floor kg; one face per day; original verified sea outlets only, all wet stocks in opening head/1"
	case v3StablePondRevision:
		p.OperatorRevision = revision
		p.TerrainRouting += "; bare singleton terminal evaporates opening water against local remaining demand and cooling only/1"
	case v3StableDrainageRevision, v3StableDrainageNumericsRevision:
		p.OperatorRevision = revision
		p.FlotationModel += "; local saline buoyancy on isolated exposed liquid and ice, no new contact or route/1"
		p.TerrainRouting = "bound static drainage/1; fixed one face per day, unproved water held; retained old bare ponds and proved bare inland terminals evaporate opening water against local demand and cooling"
	default:
		return v3StableParameters{}, fmt.Errorf("earth V3 stable: unknown recipe %q; use the executable for the archived operator revision", revision)
	}
	return p, nil
}

func (p v3StableParameters) check(pinnedSources v3MaterialIdentity) error {
	want, err := v3StableRecipe(pinnedSources, p.Atmosphere.BPhysicalD0SHA256, p.OperatorRevision)
	if err != nil {
		return err
	}
	if p.drainage() {
		if err := checkV3StableDrainagePin(p.DrainageSHA256); err != nil {
			return err
		}
		if p.WarmRecipe != "" {
			return fmt.Errorf("earth V3 stable: static drainage uses the original cold opening")
		}
		want.DrainageSHA256 = p.DrainageSHA256
	}
	if p.WarmRecipe != "" {
		if !v3CValidBD0(p.WarmProofSHA) {
			return fmt.Errorf("earth V3 stable: missing exact alternative opening certificate")
		}
		want.bindWarm(p.WarmProofSHA)
	}
	if p.InitialStateSHA != "" {
		if !v3CValidBD0(p.InitialStateSHA) || p.WarmRecipe != "" {
			return fmt.Errorf("earth V3 stable: missing LGM source digest or multiple alternative openings")
		}
		want.InitialStateSHA = p.InitialStateSHA
	}
	if !v3CValidBD0(p.Atmosphere.BPhysicalD0SHA256) ||
		p != want ||
		p.Atmosphere.InheritedB.InheritedA.LimitDays < 21*365 {
		return fmt.Errorf("earth V3 stable: different native identity, materials, or long horizon")
	}
	return nil
}

func checkV3StableDrainagePin(pin string) error {
	if pin != "" && pin == v3StableIceDrainageManifestSHA256 {
		return nil
	}
	if pin != v3StableDrainageManifestSHA256 && pin != v3StableAnnualDrainageManifestSHA256 {
		return fmt.Errorf("earth V3 stable: drainage-v1 requires an exact reviewed manifest SHA-256 compiled into this executable")
	}
	return nil
}

func makeV3StableOcean(material v3Materials) (v3Materials, error) {
	ocean, err := wetstep.NewSimpleWithRouteEvidence(material.topology, material.routeSourceSHA, material.routes)
	if err != nil {
		return v3Materials{}, err
	}
	material.wet = ocean
	return material, nil
}

// This is an equality check on the newly born stock, not a migration. The
// actual stable state keeps its new scheme and hash. Only an in-memory
// pre-fallout birth with zero new material may be projected to the old B hash.
func checkV3StableBirthMatchesB(newBirth v3.State, pinnedPhysicalBD0 string) error {
	if newBirth.Day != 0 || newBirth.Wet.Scheme != wetstep.SimpleStateScheme || !v3CValidBD0(pinnedPhysicalBD0) {
		return fmt.Errorf("earth V3 stable: requires a fresh paired B birth")
	}
	for i, n := range newBirth.Wet.Nodes {
		if n.DetachedSnowKg != 0 || n.DetachedSnowSensibleJ != (model.WideJ{}) ||
			n.DetachedProvedKg != 0 || n.DetachedPatchLo != 0 || n.DetachedPatchHi != 0 {
			return fmt.Errorf("earth V3 stable: new piece of its birth at wet node %d is not zero", i)
		}
	}
	newBirth.Wet.Scheme = wetstep.StateScheme // only affects this by-value projection
	if hashV3State(newBirth) != pinnedPhysicalBD0 {
		return fmt.Errorf("earth V3 stable: stable D0 stocks do not match the independently verified physical B birth")
	}
	return nil
}

func checkV3StablePhysicalDay(day int, candidate cloudfallout.DayResult, supports []wetstep.Support) error {
	state := candidate.State.Core
	t := candidate.Trace.FinalTemperature // final C H, never the original B air projection
	if state.Day != int64(day) || state.Wet.Scheme != wetstep.SimpleStateScheme ||
		len(t) != len(state.Dry) || len(supports) != len(state.Wet.Nodes) {
		return fmt.Errorf("earth V3 stable D%d: candidate lost actual final temperature/support/scheme", day)
	}
	for cell, temperature := range t {
		if temperature.AirMK < 173_150 || temperature.AirMK > 338_150 {
			return fmt.Errorf("earth V3 stable D%d: cell %d has air temperature %d mK outside existing hard gate", day, cell, temperature.AirMK)
		}
	}
	for i, n := range state.Wet.Nodes {
		s := supports[i]
		if s.AreaM2 <= 0 || s.AreaM2 > math.MaxInt64/v3StableSeaIceLimitKgM2 || n.Column.IceKg < 0 ||
			n.Column.IceKg > s.AreaM2*v3StableSeaIceLimitKgM2 {
			return fmt.Errorf("earth V3 stable D%d: node %d class %d fails the existing modeled saline ice thickness gate", day, i, s.Class)
		}
	}
	return nil
}

func (p v3StableParameters) waterHead() bool {
	return p.OperatorRevision == v3StableHeadRevision || p.OperatorRevision == v3StableLocalSnowRevision || p.OperatorRevision == v3StableBergRevision
}

func (p v3StableParameters) localSnow() bool {
	return p.OperatorRevision == v3StableLocalSnowRevision || p.OperatorRevision == v3StableBergRevision || p.drainage()
}

func (p v3StableParameters) drainage() bool {
	return p.OperatorRevision == v3StableDrainageRevision || p.OperatorRevision == v3StableDrainageNumericsRevision
}

func (p v3StableParameters) latitudeAndTightPressure() bool {
	return p.OperatorRevision == v3StableNumericsRevision || p.recordsPressureIterations()
}

func (p v3StableParameters) recordsPressureIterations() bool {
	return p.OperatorRevision == v3StableNumericsReceiptRevision || p.OperatorRevision == v3StableDrainageNumericsRevision
}

func (p v3StableParameters) terminalEvaporation() bool {
	return p.OperatorRevision == v3StablePondRevision || p.waterHead() || p.drainage()
}
