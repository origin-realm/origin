package cloudc

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

// WindowWitness identifies real post-B headroom, not an extra copy of a
// local E/P allowance. The thermal owner must supply exact absolute-H bounds
// in B's same Cp*M frame and identify their remaining authorization source.
// No temperatures or numerical limits are selected by this package.
type WindowWitness struct {
	OpeningCut, CoreStateSHA256    string
	Cell                           int
	SettledAir                     model.Energy
	Available                      bool
	LowerAirH, UpperAirH           model.Energy
	BoundSource, UnavailableReason string
	WindowRecipeSHA256             string
}

func actualWindow(area int64, cut, coreSHA string, cell int, actual model.Energy, witness WindowWitness, recipe string) (cloud.ThermalWindow, error) {
	if area <= 0 || witness.OpeningCut != cut || witness.CoreStateSHA256 != coreSHA || witness.Cell != cell ||
		witness.SettledAir != actual || witness.WindowRecipeSHA256 != recipe {
		return cloud.ThermalWindow{}, fmt.Errorf("C compose: remaining heat window borrowed another B cut, cell, H or recipe")
	}
	if !witness.Available {
		if witness.UnavailableReason == "" || witness.LowerAirH != (model.Energy{}) || witness.UpperAirH != (model.Energy{}) {
			return cloud.ThermalWindow{}, fmt.Errorf("C compose: unavailable heat window needs an explicit reason, not hidden bounds")
		}
		return cloud.ThermalWindow{}, nil
	}
	if witness.BoundSource == "" || witness.UnavailableReason != "" {
		return cloud.ThermalWindow{}, fmt.Errorf("C compose: missing real remaining-bound source")
	}
	h, err := wholeJ(actual, area)
	if err != nil {
		return cloud.ThermalWindow{}, err
	}
	low, err := wholeJ(witness.LowerAirH, area)
	if err != nil {
		return cloud.ThermalWindow{}, err
	}
	high, err := wholeJ(witness.UpperAirH, area)
	if err != nil {
		return cloud.ThermalWindow{}, err
	}
	if low.Sign() < 0 || high.Cmp(low) < 0 {
		return cloud.ThermalWindow{}, fmt.Errorf("C compose: invalid absolute B-frame heat bounds")
	}
	warming := new(big.Int).Sub(high, h)
	if warming.Sign() < 0 {
		warming.SetInt64(0)
	}
	cooling := new(big.Int).Sub(h, low)
	if cooling.Sign() < 0 {
		cooling.SetInt64(0)
	}
	w, err := energyJ(warming, area)
	if err != nil {
		return cloud.ThermalWindow{}, err
	}
	c, err := energyJ(cooling, area)
	if err != nil {
		return cloud.ThermalWindow{}, err
	}
	return cloud.ThermalWindow{Warming: w, Cooling: c}, nil
}

func wholeJ(e model.Energy, area int64) (*big.Int, error) {
	if area <= 0 || e.RemJ < 0 || e.RemJ >= area {
		return nil, fmt.Errorf("C compose: noncanonical exact area/energy")
	}
	return new(big.Int).Add(new(big.Int).Mul(big.NewInt(e.Jm2), big.NewInt(area)), big.NewInt(e.RemJ)), nil
}
func energyJ(j *big.Int, area int64) (model.Energy, error) {
	w, err := model.WideJFromBig(j)
	if err != nil {
		return model.Energy{}, err
	}
	return model.EnergyFromWideJ(w, area)
}
