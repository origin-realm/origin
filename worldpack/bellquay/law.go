package bellquay

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

func implementationName(verb spec.VerbID) string { return "bellquay/" + string(verb) + "-v1" }

// Host installs the public laws and optionally one author observation transform.
func Host(extra *genesis.HostBinding, project genesis.ObservationTransform) (*kernel.Host, genesis.HostRegistry, error) {
	var offers []genesis.HostBinding
	callables := make(map[string]genesis.LawImplementation)
	offer := func(name spec.VerbID, callable genesis.LawImplementation, reads, writes []string) {
		implementation := implementationName(name)
		offers = append(offers, genesis.HostBinding{
			Kind: genesis.HostLaw, Implementation: implementation, Version: LawVersion, Reads: reads, Writes: writes,
		})
		callables[implementation] = callable
	}

	// Installation claims do not consult the package or the realm builder.
	offer("rest", recordRest, []string{"world.time"}, []string{restPath})
	offer("idle", inactiveLaw, []string{restPath}, []string{restPath})
	offer("admit-visitor", inactiveLaw, []string{restPath}, []string{restPath})
	offers = append(offers, genesis.HostBinding{
		Kind: genesis.HostTransform, Implementation: StatusTransform, Version: LawVersion,
		Reads: []string{SlotPath("low-bell", "status"), SlotPath("high-bell", "status")},
	})
	for _, slot := range []spec.EntityID{"low-bell", "high-bell"} {
		owner, due := SlotPath(slot, "holder"), SlotPath(slot, "due")
		status, resolved := SlotPath(slot, "status"), SlotPath(slot, "resolved-at")
		reads := []string{owner, due, status, "world.time"}
		offer(spec.VerbID("undertake-"+string(slot)), register("undertake", slot), reads, []string{owner, status})
		offer(spec.VerbID("attend-"+string(slot)), noChange, []string{attendancePath}, []string{attendancePath})
		offer(spec.VerbID("fulfil-"+string(slot)), register("fulfil", slot), append(slices.Clone(reads), attendancePath), []string{status, resolved, attendancePath})
		offer(spec.VerbID("withdraw-"+string(slot)), register("withdraw", slot), reads, []string{status, resolved})
	}
	transforms := map[string]genesis.ObservationTransform{
		StatusTransform: func(invocation genesis.ObservationInvocation) (any, error) { return invocation.Value, nil },
	}
	if extra != nil {
		offers = append(offers, *extra)
		transforms[extra.Implementation] = project
	}
	for index, binding := range offers {
		digest, err := genesis.SealHostBinding(binding)
		if err != nil {
			return nil, genesis.HostRegistry{}, err
		}
		offers[index].Digest = digest
	}
	registry, err := genesis.NewHostRegistry(offers...)
	if err != nil {
		return nil, genesis.HostRegistry{}, err
	}
	book := genesis.HostBook{Name: "bellquay-duty-registry", Version: "1.0.0", Surface: []string{"attendance", "dated-undertaking"}}
	book.Digest, err = genesis.SealHostBook(book)
	if err != nil {
		return nil, genesis.HostRegistry{}, err
	}
	registry, err = registry.OfferBooks(book)
	if err != nil {
		return nil, genesis.HostRegistry{}, err
	}
	host, err := kernel.NewHost(registry, kernel.RuntimeBindings{
		Laws: callables, Transforms: transforms,
	})
	return host, registry, err
}

func noChange(genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	return genesis.LawImplementationResult{}, nil
}

func recordRest(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	return genesis.LawImplementationResult{Values: map[string]any{
		restPath: invocation.Reads["world.time"],
	}}, nil
}

func inactiveLaw(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	return genesis.LawImplementationResult{}, fmt.Errorf("inactive law %q reached execution", invocation.Law.LawID)
}

func register(operation string, slot spec.EntityID) genesis.LawImplementation {
	return func(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
		holderPath, statePath := SlotPath(slot, "holder"), SlotPath(slot, "status")
		holder, okHolder := invocation.Reads[holderPath].(string)
		status, okStatus := invocation.Reads[statePath].(string)
		due, err := integer(invocation.Reads[SlotPath(slot, "due")])
		if err != nil || !okHolder || !okStatus {
			return genesis.LawImplementationResult{}, fmt.Errorf("invalid typed registry state for %s", slot)
		}
		now := int64(invocation.Moment)
		actor := string(invocation.Subject.SelfID)
		refuse := func(guard string) (genesis.LawImplementationResult, error) {
			return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialPreconditionUnsatisfied, guard)
		}
		effects := make(map[string]any)
		if operation == "undertake" {
			if status != "free" {
				return refuse("slot-already-used")
			}
			if now >= due {
				return refuse("undertaking-deadline")
			}
			effects[holderPath], effects[statePath] = actor, "open"
			return genesis.LawImplementationResult{Values: effects}, nil
		}
		if status != "open" {
			return refuse("no-open-undertaking")
		}
		if holder != actor {
			return refuse("wrong-owner")
		}
		switch operation {
		case "fulfil":
			if now != due {
				return refuse("outside-due-moment")
			}
			effects[statePath] = "fulfilled"
		case "withdraw":
			if now >= due {
				return refuse("withdrawal-deadline")
			}
			effects[statePath] = "withdrawn"
		default:
			return genesis.LawImplementationResult{}, fmt.Errorf("unknown registry operation %q", operation)
		}
		effects[SlotPath(slot, "resolved-at")] = now
		return genesis.LawImplementationResult{Values: effects}, nil
	}
}

func integer(value any) (int64, error) {
	switch number := value.(type) {
	case int64:
		return number, nil
	case json.Number:
		return number.Int64()
	case int:
		return int64(number), nil
	default:
		return 0, fmt.Errorf("expected integral fact, got %T", value)
	}
}
