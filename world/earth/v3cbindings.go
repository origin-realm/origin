package earth

import (
	"encoding/json"

	"github.com/origin-realm/origin/world/earth/v3/cloudc"
	cloudcaudit "github.com/origin-realm/origin/world/earth/v3audit/cloudc"
)

func compileV3C(material v3Materials, params v3CParameters, parameterSHA string, birth []v3BBirthColumn) (*v3CClock, error) {
	bParams, err := json.Marshal(params.InheritedB)
	if err != nil {
		return nil, err
	}
	bPhysicsSHA := v2Digest(bParams)
	core, thermal, err := compileV3B(material, params.InheritedB, bPhysicsSHA, birth, true)
	if err != nil {
		return nil, err
	}
	grid := material.input.Grid
	pressure := make([]float64, len(birth))
	for cell, column := range birth {
		pressure[cell] = column.PressurePa()
	}
	columns, err := cloudc.BindColumns(grid, thermal.AirMesh(), pressure)
	if err != nil {
		return nil, err
	}
	window, err := cloudc.NewPostBWindows(grid, columns)
	if err != nil {
		return nil, err
	}
	identity := cloudc.Identity{
		BPhysicsSHA256: bPhysicsSHA, BAtmosphereSHA256: params.InheritedB.BirthSHA256,
		BPhysicalD0SHA256: params.BPhysicalD0SHA256, ColumnsSHA256: cloudc.ColumnsSHA256(columns),
		CloudCodeSHA256: params.CloudSourceSHA256, WindowRecipeSHA256: params.AirWindowRecipeSHA256,
		CloudRecipeID: params.CloudProfileID, FalloutPolicyID: params.FalloutPolicyID,
	}
	return bindV3CClock(core, params, parameterSHA, cloudc.Operators{
		Identity: identity, Columns: columns, RemainingWindows: window,
	}, cloudcaudit.Audit)
}
