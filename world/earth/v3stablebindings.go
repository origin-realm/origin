package earth

import (
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	nextgate "github.com/origin-realm/origin/world/earth/stability/next"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/v3/cloudc"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
	"github.com/origin-realm/origin/world/earth/v3audit"
	falloutaudit "github.com/origin-realm/origin/world/earth/v3audit/cloudfallout"
	"github.com/origin-realm/origin/world/earth/water/cloudlanding"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

func compileV3Stable(m v3Materials, p v3StableParameters, parameterSHA string, birth []v3BBirthColumn, warm []byte, drainageDir string, lgm *lgmOpening) (*v3FalloutClock, error) {
	return bindV3Stable(m, p, parameterSHA, birth, warm, drainageDir, lgm, nil)
}

func bindV3Stable(m v3Materials, p v3StableParameters, parameterSHA string, birth []v3BBirthColumn, warm []byte, drainageDir string, lgm *lgmOpening, resume *v3ClockRestore) (*v3FalloutClock, error) {
	if err := p.check(m.identity); err != nil {
		return nil, err
	}
	baseWet := m.wet
	var pairedRoutes *falloutaudit.StableDrainageBirthSources
	if p.drainage() {
		pairedRoutes = &falloutaudit.StableDrainageBirthSources{RunoffSHA256: m.runoff.SourceSHA256, Routes: m.routes}
		var err error
		if p.DrainageSHA256 == v3StableIceDrainageManifestSHA256 {
			m.runoff, err = runoff.WithIceSurfaceDrainageTable(m.runoff, drainageDir, p.DrainageSHA256, runoff.IceDrainageBaseline{
				ManifestSHA256:     v3StableAnnualDrainageManifestSHA256,
				BareRoutesSHA256:   "77db33a01026e28b1e3d3728337b5f8778677c7b4d3aa6c134da1973a0e9a40a",
				LocalOutletsSHA256: "b542f6b959cdc297cf33d9537d2263cf2275f50423865ca2c78e4d628c14e63f",
				Redirect: &runoff.IceRedirectBaseline{
					ManifestSHA256:        "33eeab71a51bdd97267b20aa8f477ee19a1f113d9ddc1828f483b2d8f72f0be5",
					DomainsSHA256:         "d5c68b3cfdc91018396b75a868ecf24c08dd9037dd2d2247efd1432d1f832836",
					UnchangedRoutesSHA256: "83eaab70e3c9178db074434ccf386260fbd1151c98955a7722a134256c6e6cdb",
				},
			})
		} else {
			m.runoff, err = runoff.WithDrainageTable(m.runoff, drainageDir, p.DrainageSHA256)
		}
		if err != nil {
			return nil, err
		}
		m.routes = v3WetRoutes(m.runoff, m.ice)
		m.routeSourceSHA = v2Digest([]byte("soliii-globe-v3-route-sources/1\n" + m.runoff.SourceSHA256 + "\n" + m.ice.SourceSHA256 + "\n"))
	}
	if p.DrainageSHA256 != m.runoff.Drainage.SHA256() {
		return nil, fmt.Errorf("earth V3 stable: actual runoff graph and recipe pin name different drainage tables")
	}
	if p.LandingPolicy != cloudfallout.MaterialLandingPolicy || p.ExtraPolicyID != cloudlanding.StableExtraPolicyV1 {
		return nil, fmt.Errorf("earth V3 stable: production receivers do not bind the fixed phase-specific extra law")
	}
	if p.localSnow() {
		m.topology = m.topology.WithLocalSnowLoad()
	}
	if p.OperatorRevision == v3StableBergRevision {
		m.topology = m.topology.WithIcebergAfterSnow()
	}
	buildOcean, buildRadiation := wetstep.NewSimpleWithRouteEvidence, heat.NewV2Radiation
	if p.latitudeAndTightPressure() {
		buildOcean, buildRadiation = wetstep.NewSimpleWithTightPressure, heat.NewV2RadiationWithLatitudeBands
	}
	ocean, err := buildOcean(m.topology, m.routeSourceSHA, m.routes)
	if err != nil {
		return nil, err
	}
	m.wet = ocean
	m.runoff.WaterSurfaceHead = p.waterHead()
	if p.terminalEvaporation() {
		// Both the actual operator and the independent source audit bind this
		// graph. The raw terrain and B opening inventory are unchanged.
		m.runoff, err = runoff.WithBareTerminalEvaporation(m.runoff)
		if err != nil {
			return nil, err
		}
	}
	oldRecipe := p.Atmosphere
	bBody, err := json.Marshal(oldRecipe.InheritedB)
	if err != nil {
		return nil, err
	}
	bPhysicsSHA := v2Digest(bBody)
	var core *v3Clock
	var thermal *heat.V3BThermal
	actualD0 := oldRecipe.BPhysicalD0SHA256
	var openingSchema string
	var originalOpening v3.State
	var lgmLedger *lgmOpeningLedger
	if resume == nil {
		core, thermal, err = compileV3BBirthCoreWithRadiation(m, oldRecipe.InheritedB, bPhysicsSHA, birth, true, !p.drainage(), buildRadiation)
		if err != nil {
			return nil, err
		}
		pairedBirth := core.initial
		if p.drainage() {
			// Under the original route identity the same stocks must prove B D0.
			bWet, err := baseWet.InitialState(pairedBirth.Wet.Nodes)
			if err != nil {
				return nil, err
			}
			pairedBirth.Wet.RouteSHA256 = bWet.RouteSHA256
		}
		if err := checkV3StableBirthMatchesB(pairedBirth, oldRecipe.BPhysicalD0SHA256); err != nil {
			return nil, err
		}
		if p.drainage() {
			core.initial.RunoffSHA256 = m.runoff.SourceSHA256
			core.current = core.initial
			core.genesis.StateSHA256 = hashV3State(core.initial)
			core.receipt = core.genesis
		}
		if p.WarmRecipe != "" {
			certificate, err := applyWarmD0(core, thermal, warm, actualD0)
			if err != nil {
				return nil, err
			}
			body, err := json.Marshal(certificate)
			if err != nil || v2Digest(body) != p.WarmProofSHA {
				return nil, fmt.Errorf("earth stable: January air and D365 sea ice do not reproduce the locked D0 certificate")
			}
			actualD0 = certificate.PhysicalSHA
			bPhysicsSHA = v2Digest([]byte(bPhysicsSHA + "\n" + p.WarmRecipe + "\n" + p.WarmProofSHA))
		} else if warm != nil {
			return nil, fmt.Errorf("earth stable: unexpected ice data on the original opening")
		}
		if (lgm != nil) != (p.InitialStateSHA != "") {
			return nil, fmt.Errorf("earth stable: missing or unbound LGM opening")
		}
		originalOpening = core.initial
		if lgm != nil {
			lgmLedger, err = applyLGMOpening(core, thermal, lgm, actualD0)
			if err != nil {
				return nil, err
			}
			actualD0 = lgmLedger.PhysicalStateSHA
			openingSchema = lgm.Schema
		}
	} else {
		// Restore binds the same equations, but never builds or applies D0.
		core, thermal, err = bindV3BCore(m, oldRecipe.InheritedB, bPhysicsSHA, birth, true, !p.drainage(), buildRadiation)
		if err != nil {
			return nil, err
		}
		actualD0 = resume.physicalD0SHA
		openingSchema = resume.openingSchema
	}
	if p.InitialStateSHA != "" {
		bPhysicsSHA = v2Digest([]byte(bPhysicsSHA + "\n" + openingSchema + "\n" + p.InitialStateSHA))
	}

	grid := m.input.Grid
	ps := make([]float64, len(birth))
	for i, column := range birth {
		ps[i] = column.PressurePa()
	}
	columns, err := cloudc.BindColumns(grid, thermal.AirMesh(), ps)
	if err != nil {
		return nil, err
	}
	base := cloudfallout.Binding{Layout: grid, Columns: columns, Sites: core.physical.Sites()}
	sources := falloutaudit.FullSources{
		ForcingAt: m.input.At,
		DriversAt: func(openingDay int64) []model.V2Drivers {
			date := calendarFor(int(openingDay) + 1)
			fixed := model.V2Drivers{DayOfYear: date.DayOfYear,
				CO2MilliPPM: oldRecipe.InheritedB.InheritedA.Climate.Gases.CO2MilliPPM}
			out := make([]model.V2Drivers, len(grid.Cells))
			for i := range out {
				out[i] = fixed
			}
			return out
		},
	}
	var independent cloudfallout.AuditFull
	if lgmLedger != nil {
		independent, err = falloutaudit.BindStableLGM(base, m.topology, m.routeSourceSHA, m.routes, m.runoff, m.ice, sources, pairedRoutes,
			falloutaudit.StableLGMBirth{Original: originalOpening, OriginalSHA256: oldRecipe.BPhysicalD0SHA256, OpeningSHA256: lgmLedger.PhysicalStateSHA})
	} else {
		independent, err = falloutaudit.BindStable(base, m.topology, m.routeSourceSHA, m.routes, m.runoff, m.ice, sources, pairedRoutes)
	}
	if err != nil {
		return nil, err
	}
	wetAudit, err := v3audit.NewWet(m.topology, m.routeSourceSHA, m.routes)
	if err != nil {
		return nil, err
	}
	binding := cloudfallout.FullBinding{
		Base: base, Wet: m.wet, WetSupports: m.topology.Nodes(), IceSupports: m.ice.Supports,
		Terrain: core.physical, DryCapacity: wetstep.SimpleDryCapacityKg,
		VerifyWet: func(wetstep.State, []wetstep.Posting, []wetstep.PhaseWindow, wetstep.Result) error {
			return fmt.Errorf("earth V3 stable: simple ocean cannot be accepted by the legacy wet verifier")
		},
		VerifyWetSimple: func(prior wetstep.State, posts []wetstep.Posting, phases []wetstep.PhaseWindow, grants []wetstep.SimpleContactGrant, result wetstep.Result) error {
			_, err := wetAudit.CheckWetSimple(prior, posts, phases, grants, result, model.SecondsPerDay)
			return err
		},
	}
	x := p.ExtraFallout
	id := cloudfallout.Identity{
		PostAdjustment: cloudc.Identity{
			BPhysicsSHA256: bPhysicsSHA, BAtmosphereSHA256: oldRecipe.InheritedB.BirthSHA256,
			BPhysicalD0SHA256: actualD0, ColumnsSHA256: cloudc.ColumnsSHA256(columns),
			CloudCodeSHA256: oldRecipe.CloudSourceSHA256, WindowRecipeSHA256: oldRecipe.AirWindowRecipeSHA256,
			CloudRecipeID: oldRecipe.CloudProfileID, FalloutPolicyID: cloudc.RetainFalloutPolicy,
		},
		Enabled: true, FalloutRecipeID: oldRecipe.FalloutRecipeID, FalloutCodeSHA256: oldRecipe.FalloutCodeSHA256,
		SitesSHA256: cloudfallout.SitesSHA256(base.Sites), LandingPolicyID: p.LandingPolicy,
		ReceiverCodeSHA256: p.ReceiverCodeSHA, ExtraPolicyID: p.ExtraPolicyID,
		BareExtraLiquid: x.BareLiquid, BareExtraIce: x.BareIce,
		GroundedExtraLiquid: x.GroundedLiquid, GroundedExtraIce: x.GroundedIce,
		WetExtraLiquid: x.WetLiquid, WetExtraIce: x.WetIce, ShelfExtraLiquid: x.ShelfLiquid, ShelfExtraIce: x.ShelfIce,
	}
	hydro, err := indexV3D4Retention(m.runoff)
	if err != nil {
		return nil, err
	}
	drainage, err := indexV3StableDrainage(m.runoff, hydro.byID, wetAudit.RouteSHA256())
	if err != nil {
		return nil, err
	}
	boundCore := core.initial
	if resume != nil {
		boundCore = resume.state.Core
		if resume.state.Identity != id || boundCore.RunoffSHA256 != m.runoff.SourceSHA256 ||
			boundCore.IceSupportsSHA256 != m.ice.SourceSHA256 {
			return nil, fmt.Errorf("earth clock: restored state differs from the bound physical identities")
		}
		if err := wetAudit.CheckSimpleState(boundCore.Wet); err != nil {
			return nil, err
		}
	}
	delivery, err := indexV3DrainageDelivery(drainage, m.runoff, binding.WetSupports, boundCore)
	if err != nil {
		return nil, err
	}
	var initial, state cloudfallout.State
	var genesis, receipt model.DayReceipt
	var sealed *lgmSealedOpening
	if resume == nil {
		initial, err = cloudfallout.NewFullBirth(core.initial, id, binding, actualD0)
		if err != nil {
			return nil, err
		}
		stateSHA, err := hashV3FalloutState(initial)
		if err != nil {
			return nil, err
		}
		genesis = model.DayReceipt{StateSHA256: stateSHA, Budget: core.genesis.Budget}
		if lgmLedger != nil {
			sealed, err = lgmLedger.seal(lgm.Schema, p.InitialStateSHA, stateSHA)
			if err != nil {
				return nil, err
			}
			if err := sealed.annotate(&genesis.Budget); err != nil {
				return nil, err
			}
		}
		state, receipt = initial, genesis
	} else {
		state, genesis, receipt, sealed = resume.state, resume.genesis, resume.receipt, resume.lgm
	}
	mapper, err := newV3StableStateMapper(grid, columns, binding.WetSupports, binding.IceSupports, m.runoff,
		state, len(state.Core.Wet.PressureRemainderKg), func(state v3.State) ([]model.Temperatures, error) {
			return core.physical.CloudFalloutTemperatures(grid, state)
		})
	if err != nil {
		return nil, err
	}
	// The independent full audit, the wet solver, D4 and the mapper each
	// own their projections. Keep source digests, not an unused second graph.
	core.materials.runoff.Graph = runoff.RunoffGraph{}
	clock := &v3FalloutClock{core: core, parameterSHA: parameterSHA, binding: binding, audit: independent,
		initial: initial, current: state, genesis: genesis, receipt: receipt,
		stable: &v3FalloutStable{profile: p, terrain: hydro, drainage: drainage, delivery: delivery, mapper: mapper, lgm: sealed}}
	if resume != nil {
		clock.restoredAt = receipt.Day
	}
	return clock, nil
}

type v3FalloutStable struct {
	profile         v3StableParameters
	terrain         *v3D4RetentionIndex
	drainage        *v3DrainageIndex
	delivery        *v3DeliveryIndex
	deliveryDay     *v3DeliveryDay // the single native candidate, populated before ACK
	mapper          *v3StableStateMapper
	lgm             *lgmSealedOpening
	candidateMicros int64 // one computed cut, never part of the native outcome
}

type v3StableObservation struct {
	PressureIterations  int                               `json:"pressure_iterations"`
	PlantCO2            *nextgate.CO2Proof                `json:"plant_co2,omitempty"`
	RunoffClasses       *v3DrainageObservation            `json:"runoff_classes,omitempty"`
	RunoffDelivery      *v3DeliveryObservation            `json:"runoff_delivery,omitempty"`
	Polar               *v3PolarCut                       `json:"polar_cut,omitempty"`
	Gross               map[string]v3StockFlow            `json:"gross_stock_flows_kg,omitempty"`
	CandidateWallMicros int64                             `json:"candidate_wall_us"`
	Terrain             v3D4Retention                     `json:"d4_terrain"`
	WetContact          map[string]v3StableWarmReport     `json:"wet_warm_contact"`
	FalloutReceivers    map[string]v3StableLandingSummary `json:"fallout_receivers"`
	Inventory           *v3StableSharedGuardSnapshot      `json:"shared_inventory_guard,omitempty"`
	BareLandMonth       []v3StableFloraMonth              `json:"selected_bare_land_month,omitempty"`
}

func (s *v3FalloutStable) observe(result cloudfallout.DayResult, support []wetstep.Support) (v3StableObservation, error) {
	o := v3StableObservation{CandidateWallMicros: s.candidateMicros, PressureIterations: result.Trace.Receivers.FinalWet.PressureIterations}
	var err error
	o.Terrain, err = s.terrain.read(result.State.Core, result.Trace.Receivers.FinalWet.Postings)
	if err != nil {
		return v3StableObservation{}, err
	}
	if s.profile.terminalEvaporation() {
		o.Terrain.Pond, err = v3PondPayments(result.Trace.Core.RunoffOpeningEvap)
		if err != nil {
			return v3StableObservation{}, err
		}
	}
	if s.profile.waterHead() {
		o.Terrain.Movement, err = s.terrain.headLedger(result.Trace.Core, o.Terrain.ReturnedToCertifiedWaterKg)
		if err != nil {
			return v3StableObservation{}, err
		}
	}
	o.WetContact, err = summarizeV3StableWarmLaw(result.Trace, s.profile.OperatorRevision == v3StableBergRevision)
	if err != nil {
		return v3StableObservation{}, err
	}
	o.FalloutReceivers, err = summarizeV3StableLanding(result.Trace, support, s.profile.ExtraFallout)
	if err != nil {
		return v3StableObservation{}, err
	}
	return o, nil
}
