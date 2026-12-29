package ringdial

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
)

// HostRegistry is Ring Dial's independently pinned executable surface.
func HostRegistry() (genesis.HostRegistry, error) {
	declarations := []genesis.HostBinding{
		{Kind: genesis.HostLaw, Implementation: lawTurn, Version: "0.1.0",
			Reads: []string{"ring.gate", "ring.hour", "ring.turns"}, Writes: []string{"ring.hour", "ring.turns"}},
		{Kind: genesis.HostMaterializer, Implementation: materializerID, Version: "0.1.0",
			Writes: []string{"entities.ring.hour"}},
		{Kind: genesis.HostProjection, Implementation: projectionID, Version: "0.1.0",
			Reads: []string{"entities.ring.hour"}},
		{Kind: genesis.HostTransform, Implementation: transformHour, Version: "1.0.0",
			Reads: []string{"ring.hour"}},
	}
	bindings := make([]genesis.HostBinding, 0, len(declarations))
	for _, binding := range declarations {
		digest, err := genesis.SealHostBinding(binding)
		if err != nil {
			return genesis.HostRegistry{}, err
		}
		binding.Digest = digest
		bindings = append(bindings, binding)
	}
	return genesis.NewHostRegistry(bindings...)
}

// RuntimeBindings supplies the chosen deterministic Ring Dial implementations.
func RuntimeBindings() kernel.RuntimeBindings {
	return kernel.RuntimeBindings{
		Laws: map[string]genesis.LawImplementation{
			lawTurn: turn,
		},
		Materializers: map[string]genesis.MaterializerImplementation{
			materializerID: still,
		},
		Projections: map[string]genesis.ProjectionImplementation{
			projectionID: hourProjection,
		},
		Transforms: map[string]genesis.ObservationTransform{
			transformHour: hourTransform,
		},
	}
}

// turn advances a cyclic hour. The declared precondition is boolean true;
// three-valued gating lives only in this implementation.
func turn(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	gate, ok := invocation.Reads["ring.gate"].(string)
	if !ok {
		return genesis.LawImplementationResult{}, errors.New("ring-dial: gate is not a string")
	}
	switch gate {
	case "unknown":
		return genesis.LawImplementationResult{}, genesis.Refuse(
			genesis.DenialPreconditionUnsatisfied, "ternary-unknown",
		)
	case "no":
		return genesis.LawImplementationResult{}, genesis.Refuse(
			genesis.DenialPreconditionUnsatisfied, "ternary-no",
		)
	case "yes":
	default:
		return genesis.LawImplementationResult{}, fmt.Errorf("ring-dial: unknown gate %q", gate)
	}
	hour, ok := asInt64(invocation.Reads["ring.hour"])
	if !ok {
		return genesis.LawImplementationResult{}, errors.New("ring-dial: hour is not an integer")
	}
	turns, ok := asInt64(invocation.Reads["ring.turns"])
	if !ok {
		return genesis.LawImplementationResult{}, errors.New("ring-dial: turns is not an integer")
	}
	return genesis.LawImplementationResult{Values: map[string]any{
		"ring.hour":  (hour + 1) % HourPeriod,
		"ring.turns": turns + 1,
	}}, nil
}

func still(genesis.MaterializationInvocation) (genesis.GeneratedDetail, error) {
	return genesis.GeneratedDetail{Values: map[string]any{
		"entities.ring.hour": int64(0),
	}}, nil
}

func hourProjection(detail map[string]any) (map[string]any, error) {
	value, present := detail["entities.ring.hour"]
	if !present {
		return nil, errors.New("ring-dial: hour projection refuses absent detail")
	}
	return map[string]any{"entities.ring.hour": value}, nil
}

func hourTransform(invocation genesis.ObservationInvocation) (any, error) {
	value, ok := asInt64(invocation.Value)
	if !ok {
		return nil, fmt.Errorf("ring-dial: hour transform requires an integer, got %T", invocation.Value)
	}
	return value, nil
}

func asInt64(value any) (int64, bool) {
	switch numbered := value.(type) {
	case int64:
		return numbered, true
	case int:
		return int64(numbered), true
	case json.Number:
		parsed, err := numbered.Int64()
		return parsed, err == nil
	default:
		return 0, false
	}
}
