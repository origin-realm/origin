package earth

import (
	"encoding/json"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3/cloudc"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
	"github.com/origin-realm/origin/world/earth/v3audit"
	falloutaudit "github.com/origin-realm/origin/world/earth/v3audit/cloudfallout"
)

func compileV3Fallout(m v3Materials, params v3FalloutParameters, parameterSHA string, birth []v3BBirthColumn) (*v3FalloutClock, error) {
	bBody, err := json.Marshal(params.InheritedB)
	if err != nil {
		return nil, err
	}
	bPhysicsSHA := v2Digest(bBody)
	core, thermal, err := compileV3B(m, params.InheritedB, bPhysicsSHA, birth, true)
	if err != nil {
		return nil, err
	}
	grid := m.input.Grid
	pressure := make([]float64, len(birth))
	for i, column := range birth {
		pressure[i] = column.PressurePa()
	}
	columns, err := cloudc.BindColumns(grid, thermal.AirMesh(), pressure)
	if err != nil {
		return nil, err
	}
	base := cloudfallout.Binding{Layout: grid, Columns: columns, Sites: core.physical.Sites()}
	wetAudit, err := v3audit.NewWet(m.topology, m.routeSourceSHA, m.routes)
	if err != nil {
		return nil, err
	}
	sources := falloutaudit.FullSources{
		ForcingAt: m.input.At,
		DriversAt: func(openingDay int64) []model.V2Drivers {
			date := calendarFor(int(openingDay) + 1)
			fixed := model.V2Drivers{DayOfYear: date.DayOfYear, CO2MilliPPM: params.InheritedB.InheritedA.Climate.Gases.CO2MilliPPM}
			out := make([]model.V2Drivers, len(grid.Cells))
			for i := range out {
				out[i] = fixed
			}
			return out
		},
	}
	audit, err := falloutaudit.BindFull(base, m.topology, m.routeSourceSHA, m.routes, m.runoff, m.ice, sources)
	if err != nil {
		return nil, err
	}
	binding := cloudfallout.FullBinding{Base: base, Wet: m.wet, WetSupports: m.topology.Nodes(),
		IceSupports: m.ice.Supports, Terrain: core.physical, DryCapacity: wetstep.SimpleDryCapacityKg,
		VerifyWet: func(state wetstep.State, posts []wetstep.Posting, phases []wetstep.PhaseWindow, result wetstep.Result) error {
			_, err := wetAudit.CheckWet(state, posts, phases, result, model.SecondsPerDay)
			return err
		},
	}
	id := cloudfallout.Identity{
		PostAdjustment: cloudc.Identity{BPhysicsSHA256: bPhysicsSHA, BAtmosphereSHA256: params.InheritedB.BirthSHA256,
			BPhysicalD0SHA256: params.BPhysicalD0SHA256, ColumnsSHA256: cloudc.ColumnsSHA256(columns),
			CloudCodeSHA256: params.CloudSourceSHA256, WindowRecipeSHA256: params.AirWindowRecipeSHA256,
			CloudRecipeID: params.CloudProfileID, FalloutPolicyID: cloudc.RetainFalloutPolicy},
		Enabled: true, FalloutRecipeID: params.FalloutRecipeID, FalloutCodeSHA256: params.FalloutCodeSHA256,
		SitesSHA256: cloudfallout.SitesSHA256(base.Sites), LandingPolicyID: params.LandingPolicyID, ReceiverCodeSHA256: params.ReceiverCodeSHA256,
		WetExtraLiquid: params.WetExtraLiquid, WetExtraIce: params.WetExtraIce,
		ShelfExtraLiquid: params.ShelfExtraLiquid, ShelfExtraIce: params.ShelfExtraIce,
	}
	return newV3FalloutClock(core, params, parameterSHA, binding, id, audit)
}
