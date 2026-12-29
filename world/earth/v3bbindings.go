package earth

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/heat/implicit"
	"github.com/origin-realm/origin/world/earth/heat/profile"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/transport"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/v3audit"
)

func compileV3B(m v3Materials, p v3BParameters, hash string, birth []v3BBirthColumn, observeJulyExchange bool) (*v3Clock, *heat.V3BThermal, error) {
	s, thermal, err := compileV3BBirthCore(m, p, hash, birth, observeJulyExchange, false)
	if err != nil {
		return nil, nil, err
	}
	audit, err := v3audit.NewWholeM2(m.topology, m.routes, m.runoff, m.ice)
	if err != nil {
		return nil, nil, err
	}
	physical := s.physical
	s.ops = func(cut string, opening v3.State) (v3.Operators, error) {
		return physical.Operators(cut, opening, audit.Audit)
	}
	s.boundOpening = func(cut string, opening v3.State) (v3.BoundOpening, error) {
		return physical.BindOpening(cut, opening, audit.Audit)
	}
	return s, thermal, nil
}

func compileV3BBirthCore(m v3Materials, p v3BParameters, hash string, birth []v3BBirthColumn, observeJulyExchange, observePolar bool) (*v3Clock, *heat.V3BThermal, error) {
	return compileV3BBirthCoreWithRadiation(m, p, hash, birth, observeJulyExchange, observePolar, heat.NewV2Radiation)
}

func compileV3BBirthCoreWithRadiation(m v3Materials, p v3BParameters, hash string, birth []v3BBirthColumn, observeJulyExchange, observePolar bool,
	buildRadiation func(profile.Config, int) (*heat.V2Radiation, error)) (*v3Clock, *heat.V3BThermal, error) {
	s, thermal, err := bindV3BCore(m, p, hash, birth, observeJulyExchange, observePolar, buildRadiation)
	if err != nil {
		return nil, nil, err
	}
	layout := m.input.Grid
	legacyMesh, err := transport.BuildMesh(layout)
	if err != nil {
		return nil, nil, err
	}
	initial, budget, err := initialV3State(m)
	if err != nil {
		return nil, nil, err
	}
	// A's in-memory D0 supplies the unchanged light, temperature profile,
	// and all nonatmospheric stocks. No A world is opened or advanced here.
	initial, budget, err = applyV3BBirth(initial, budget, layout, legacyMesh, thermal.AirMesh(), birth,
		func(c model.Cell, _ v3BBirthColumn, oldAir model.Energy) (model.Energy, error) {
			return thermal.BirthAir(c, oldAir)
		})
	if err != nil {
		return nil, nil, err
	}
	s.initial, s.current = initial, initial
	s.genesis = model.DayReceipt{StateSHA256: hashV3State(initial), Budget: budget}
	s.receipt = s.genesis
	return s, thermal, nil
}

// bindV3BCore builds the operators and forcing buffers without assigning any
// physical opening stocks. A cold start supplies D0; an Earth clock cut
// instead supplies the already acknowledged V3-C-stable state.
func bindV3BCore(m v3Materials, p v3BParameters, hash string, birth []v3BBirthColumn, observeJulyExchange, observePolar bool,
	buildRadiation func(profile.Config, int) (*heat.V2Radiation, error)) (*v3Clock, *heat.V3BThermal, error) {
	if !validV3AProfile(p.InheritedA, m.identity) {
		return nil, nil, fmt.Errorf("earth V3-B: expected frozen birth profile and source identity")
	}
	layout := m.input.Grid
	radiation, err := buildRadiation(p.InheritedA.Climate, layout.Rows)
	if err != nil {
		return nil, nil, err
	}

	thermalColumns := make([]heat.V3BColumn, len(birth))
	for i, c := range birth {
		thermalColumns[i] = heat.V3BColumn{DryMassKg: c.DryMassKg(), PressurePa: c.PressurePa()}
	}
	thermal, err := heat.NewV3BThermal(radiation, layout, thermalColumns)
	if err != nil {
		return nil, nil, err
	}
	newMesh := thermal.AirMesh()
	air, err := implicit.New(newMesh)
	if err != nil {
		return nil, nil, err
	}
	physical, err := v3.NewPhysical(v3.PhysicalConfig{
		ObserveJulyExchange:  observeJulyExchange,
		ObservePolarExchange: observePolar,
		Layout:               layout, Thermal: thermal, Wet: m.wet, Topology: m.topology, Terrain: m.runoff, Ice: m.ice,
		Atmosphere: func(h []model.Energy, vapor []int64) (model.AirTransfer, error) {
			return air.Step(h, vapor, model.SecondsPerDay, float64(p.InheritedA.AirDiffusivityM2S))
		},
	})
	if err != nil {
		return nil, nil, err
	}
	s := &v3Clock{physical: physical, readFamily: "v3-b", readOperatorRevision: p.OperatorRevision,
		birthColumns: birth, materials: m, parameters: p.InheritedA, parameterSHA: hash,
		forcing: make([]model.Forcing, len(layout.Cells)), drivers: make([]model.V2Drivers, len(layout.Cells))}
	return s, thermal, nil
}
