package catchment

import (
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

// BindingsForRain installs the native water laws with the supplied rain schedule.
// A nil schedule selects the authored legacy schedule.
func BindingsForRain(raining func(spec.WorldMoment) bool) kernel.RuntimeBindings {
	if raining == nil {
		raining = defaultRain
	}
	forcing := func(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
		return forceRain(invocation, raining(invocation.Moment))
	}
	return runtimeBindings(DriverImplementation, forcing)
}

func ExperimentBindings() kernel.RuntimeBindings {
	return runtimeBindings(ExperimentDriverImplementation, experimentForcing)
}

func runtimeBindings(forcingImplementation string, forcing genesis.LawImplementation) kernel.RuntimeBindings {
	return kernel.RuntimeBindings{
		Laws: map[string]genesis.LawImplementation{
			forcingImplementation: forcing,
			InspectImplementation: inspect,
			CollectImplementation: collect,
			ClearImplementation:   clear,
			RestImplementation:    rest,
		},
		Transforms: map[string]genesis.ObservationTransform{
			IdentityTransform: func(invocation genesis.ObservationInvocation) (any, error) {
				return whole(invocation.Value)
			},
		},
	}
}

func defaultRain(moment spec.WorldMoment) bool { return RainMoments[moment] }

func experimentForcing(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	mask, err := readWhole(invocation, SubjectForcingMask)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	return forceRain(invocation, mask&(int64(1)<<uint64(invocation.Moment)) != 0)
}

func forceRain(invocation genesis.LawInvocation, raining bool) (genesis.LawImplementationResult, error) {
	reserve, err := readWhole(invocation, SubjectReserve)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	store, err := readWhole(invocation, SubjectStore)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	obstruction, err := readWhole(invocation, SubjectObstruction)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	if reserve > 0 {
		reserve--
	}
	if raining {
		rain := RainClear
		if obstruction != 0 {
			rain = RainObstructed
		}
		store += rain
		if store > StoreCap {
			store = StoreCap
		}
	}
	return genesis.LawImplementationResult{Values: map[string]any{SubjectReserve: reserve, SubjectStore: store, SubjectReading: NoReading}}, nil
}
func inspect(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	effort, err := readWhole(invocation, SubjectEffort)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	if effort < InspectCost {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "insufficient effort")
	}
	obstruction, err := readWhole(invocation, SubjectObstruction)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	return genesis.LawImplementationResult{Values: map[string]any{SubjectEffort: effort - InspectCost, SubjectReading: obstruction}}, nil
}
func collect(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	effort, err := readWhole(invocation, SubjectEffort)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	store, err := readWhole(invocation, SubjectStore)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	reserve, err := readWhole(invocation, SubjectReserve)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	if effort < CollectCost || store < CollectAmount || reserve+CollectAmount > ReserveCap {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "resources unavailable")
	}
	return genesis.LawImplementationResult{Values: map[string]any{SubjectEffort: effort - CollectCost, SubjectStore: store - CollectAmount, SubjectReserve: reserve + CollectAmount}}, nil
}
func clear(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	effort, err := readWhole(invocation, SubjectEffort)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	obstruction, err := readWhole(invocation, SubjectObstruction)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	if effort < ClearCost {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "insufficient effort")
	}
	return genesis.LawImplementationResult{Values: map[string]any{SubjectEffort: effort - ClearCost, SubjectObstruction: obstruction - obstruction}}, nil
}
func rest(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	effort, err := readWhole(invocation, SubjectEffort)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	effort += RestAmount
	if effort > EffortCap {
		effort = EffortCap
	}
	return genesis.LawImplementationResult{Values: map[string]any{SubjectEffort: effort}}, nil
}
func readWhole(invocation genesis.LawInvocation, path string) (int64, error) {
	value, ok := invocation.Reads[path]
	if !ok {
		return 0, fmt.Errorf("catchment: missing read %s", path)
	}
	return whole(value)
}
func whole(value any) (int64, error) {
	switch n := value.(type) {
	case int:
		return int64(n), nil
	case int64:
		return n, nil
	case float64:
		v := int64(n)
		if float64(v) == n {
			return v, nil
		}
	case json.Number:
		return n.Int64()
	}
	return 0, fmt.Errorf("catchment: %v (%T) is not whole", value, value)
}
