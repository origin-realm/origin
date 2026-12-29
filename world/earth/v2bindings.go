package earth

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/flora"
	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/heat/implicit"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/marine"
	"github.com/origin-realm/origin/world/earth/transport"
	"github.com/origin-realm/origin/world/earth/v2"
	"github.com/origin-realm/origin/world/earth/v2audit"
	"github.com/origin-realm/origin/world/earth/water"
)

type v2Routes struct {
	SourceSHA256 string `json:"source_sha256"`
	Land         []int  `json:"land_to_open_sea"`
	Shelf        []int  `json:"shelf_to_open_sea"`
}

func (r v2Routes) digest() (string, error) {
	data, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	return v2Digest(data), nil
}

func (r v2Routes) validate(layout model.Grid, expected string) error {
	hash, err := r.digest()
	if err != nil || hash != expected {
		return errors.New("earth V2: stored calving routes differ from the parameter document")
	}
	if len(r.SourceSHA256) != 64 || len(r.Land) != len(layout.Cells) || len(r.Shelf) != len(layout.Cells) {
		return errors.New("earth V2: complete calving routes with verified source identity are required")
	}
	for index := range layout.Cells {
		for _, target := range [...]int{r.Land[index], r.Shelf[index]} {
			if target < -1 || target >= len(layout.Cells) || (target >= 0 && openWaterArea(layout.Cells[target]) <= 0) {
				return fmt.Errorf("earth V2: cell %d has an invalid calving route to %d", index, target)
			}
		}
	}
	return nil
}

func openWaterArea(cell model.Cell) int64 {
	if cell.JointKnown {
		return cell.OpenSeaM2
	}
	return cell.OceanAreaM2()
}

func bindV2(layout model.Grid, params v2Parameters, routes v2Routes) (v2.Options, error) {
	if err := routes.validate(layout, params.CalvingRoutesSHA256); err != nil {
		return v2.Options{}, err
	}
	if params.SeaDiffusivityM2S != 1_000 || params.IceDischargeDays != 3_650 {
		return v2.Options{}, errors.New("earth V2: active marine and cryosphere bindings require the fixed coefficients")
	}
	sun, err := heat.NewV2Radiation(params.Climate, layout.Rows)
	if err != nil {
		return v2.Options{}, err
	}
	mesh, err := transport.BuildMesh(layout)
	if err != nil {
		return v2.Options{}, err
	}
	air, err := implicit.New(mesh)
	if err != nil {
		return v2.Options{}, err
	}
	sea, err := marine.New(layout)
	if err != nil {
		return v2.Options{}, err
	}
	return v2.Options{
		Surface: sun.SurfaceV2SplitEvap, RequireSurface: true, Diagnose: heat.DiagnoseV2,
		Air: func(heat []model.Energy, vapor []int64) (model.AirTransfer, error) {
			return air.Step(heat, vapor, model.SecondsPerDay, float64(params.AirDiffusivityM2S))
		},
		Sea: func(heat []model.Energy, liquid []int64) (model.SeaTransfer, error) {
			return sea.Step(heat, liquid, model.SecondsPerDay)
		},
		WaterParams: func(index int, cell model.Cell, settledReference model.HeatState, driver model.V2Drivers, ice model.V2IceState) (model.V2WaterParams, error) {
			heatLimit, err := heat.IcebergMeltV2(cell, model.V2CellState{Physical: model.CellState{Heat: settledReference}, Ice: ice})
			return model.V2WaterParams{
				DayOfYear: driver.DayOfYear, LandCalvingConnected: routes.Land[index] >= 0,
				ShelfCalvingConnected: routes.Shelf[index] >= 0, IcebergMelt: heatLimit,
			}, err
		},
		Settle: water.SettleV2, RouteSolids: routes.deliver,
		Flora: flora.StepV2, Audit: v2audit.Audit,
	}, nil
}

func (r v2Routes) deliver(layout model.Grid, states []model.V2CellState, trace []model.V2CellTrace) error {
	for index := range trace {
		from := &trace[index]
		water := from.Settled
		packets := [...]struct {
			mass        int64
			cold        model.WideJ
			target      int
			destination *int
		}{
			{water.LandCalvingKg, water.LandCalvingHeatJ, r.Land[index], &from.LandCalvingTo},
			{water.FixedNonLandCalvingKg, water.FixedNonLandCalvingHeatJ, r.Shelf[index], &from.ShelfCalvingTo},
		}
		for _, packet := range packets {
			if packet.mass == 0 && packet.cold == (model.WideJ{}) {
				continue
			}
			if packet.mass <= 0 || packet.target < 0 || packet.target >= len(states) {
				return fmt.Errorf("earth V2: invalid/unrouted calving export at cell %d", index)
			}
			receiving := &states[packet.target].Ice.Iceberg
			if receiving.MassKg < 0 || packet.mass > math.MaxInt64-receiving.MassKg {
				return fmt.Errorf("earth V2: calving mass overflows receiver %d", packet.target)
			}
			area := layout.Cells[packet.target].AreaM2
			localCold, err := model.EnergyFromWideJ(packet.cold, area)
			if err != nil {
				return err
			}
			newCold, err := model.AddEnergy(receiving.Sensible, localCold, area)
			if err != nil {
				return err
			}
			incoming := &trace[packet.target]
			if packet.mass > math.MaxInt64-incoming.CalvingInKg {
				return fmt.Errorf("earth V2: calving receipts overflow receiver %d", packet.target)
			}
			totalCold, err := model.AddWideJ(incoming.CalvingInHeatJ, packet.cold)
			if err != nil {
				return err
			}
			*packet.destination = packet.target
			receiving.MassKg += packet.mass
			receiving.Sensible = newCold
			incoming.CalvingInKg += packet.mass
			incoming.CalvingInHeatJ = totalCold
		}
	}
	return nil
}
