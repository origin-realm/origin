package earth

import (
	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/heat/implicit"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/transport"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/v3audit"
)

func compileV3A(m v3Materials, p v3AParameters, parameterSHA string) (*v3Clock, error) {
	grid := m.input.Grid
	radiation, err := heat.NewV2Radiation(p.Climate, grid.Rows)
	if err != nil {
		return nil, err
	}
	// V3-A changes the surface operators, not the proven 03 atmospheric
	// grid, static column geometry, dry heat or water-vapour transfer law.
	mesh, err := transport.BuildMesh(grid)
	if err != nil {
		return nil, err
	}
	air, err := implicit.New(mesh)
	if err != nil {
		return nil, err
	}
	physical, err := v3.NewPhysical(v3.PhysicalConfig{
		Layout: grid, Radiation: radiation, Wet: m.wet, Topology: m.topology, Terrain: m.runoff, Ice: m.ice,
		Atmosphere: func(heat []model.Energy, vapor []int64) (model.AirTransfer, error) {
			return air.Step(heat, vapor, model.SecondsPerDay, float64(p.AirDiffusivityM2S))
		},
	})
	if err != nil {
		return nil, err
	}
	bindAudit := v3audit.New
	if p.OperatorRevision == v3AWholeIceAuditRevision {
		bindAudit = v3audit.NewWholeM2
	}
	audit, err := bindAudit(m.topology, m.routes, m.runoff, m.ice)
	if err != nil {
		return nil, err
	}
	return newV3Clock(m, p, parameterSHA, func(cut string, opening v3.State) (v3.Operators, error) {
		return physical.Operators(cut, opening, audit.Audit)
	})
}
