package genesis

// This file decides which deeds an aion permits to be the end of an asking.
//
// The traversal in chronos/why.go refuses a leaf that claims no root class, and
// refuses a class the covenant never declared. What it cannot do is judge
// whether a claim is *true*, because it holds the stone and not the scripture: a
// caller may hand it a map declaring any deed a genesis, and the traversal will
// find the asking well grounded. Every proof would then rest on the honesty of
// whoever assembled that map, and a proof resting on the prover's honesty is not
// a proof.
//
// So the aion is asked. Attestation weighs each claimed root against what was
// actually summoned:
//
//   - a genesis root must bear the aion's checkpoint provenance and name the
//     position-one deed that actually entered this run;
//   - a declared-law root must name a law the aion declares, together with the
//     implementation that law is pinned to — the plan requires the pin, because a
//     law whose implementation may be swapped is a law that explains nothing
//     about why the world did what it did;
//   - an external cause must bear provenance, since nothing inside the aion can
//     vouch for something that came from outside it;
//   - a resident's will must be a committed one, named by the deed it authorised.
//
// A claim that survives all of that is attested. A verification that consumes
// attested roots is proving closure against the aion; one that consumes a
// caller's unattested map is proving the caller's diligence, which no one
// doubted and no one needed.

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/origin-realm/origin/proto/spec"
)

// Errors attestation raises.
var (
	// ErrUnattestedRoot refuses a claim the summoned aion does not support.
	ErrUnattestedRoot = errors.New("genesis: the aion does not attest this root")

	// ErrUnpinnedLaw refuses a declared-law root whose provenance does not name
	// the implementation the law is pinned to.
	ErrUnpinnedLaw = errors.New("genesis: the law root names no pinned implementation")

	// ErrUnwitnessedRoot refuses an internal root whose named event or
	// commitment the stone does not bear.
	ErrUnwitnessedRoot = errors.New("genesis: the root has no inscribed witness")
)

// Attestation is the set of roots one summoned aion permits, by event.
//
// It is built once from the aion and consulted by name. Holding it as a value
// rather than a live view of the aion is deliberate: an asking is answered about
// a world as it was summoned, and an aion re-summoned differently mid-asking must
// not change which answers were already given.
type Attestation struct {
	roots map[spec.EventID]spec.CausalRoot
}

// InscriptionWitness is the read-only ledger view attestation uses to bind
// identity. It deliberately returns receipts rather than deeds so GENESIS and
// CHRONOS remain decoupled. As a structural interface it vouches only for the
// witness the caller supplied. A World-trusted attestation comes from
// kernel.Kernel, which supplies its private aion-bound Ledger and does not accept
// a caller's Attestation back into AskWhy.
type InscriptionWitness interface {
	Receipt(spec.EventID) (spec.InscriptionReceipt, error)
}

// Roots renders the attested roots as the traversal consumes them. The map is
// freshly made, so a caller cannot add a root of its own to an attested set and
// pass the result off as attested.
func (a Attestation) Roots() map[spec.EventID]spec.CausalRoot {
	echo := make(map[spec.EventID]spec.CausalRoot, len(a.roots))
	for event, root := range a.roots {
		echo[event] = root
	}
	return echo
}

// Events lists every attested event in deterministic order.
func (a Attestation) Events() []spec.EventID {
	events := make([]spec.EventID, 0, len(a.roots))
	for event := range a.roots {
		events = append(events, event)
	}
	sort.Slice(events, func(i, j int) bool { return events[i] < events[j] })
	return events
}

// AttestsPath answers whether the summoned aion declares one address,
// canonicalising it exactly as the stone does.
func (s *SummonedRealm) AttestsPath(path string) bool {
	if path == "world.time" || path == spec.SubjectSelfIDPath ||
		path == spec.SubjectIncarnationIDPath {
		return s.catalog.Declares(path)
	}
	canonical, err := spec.CanonicalAddress(path)
	if err != nil {
		return false
	}
	return s.catalog.Declares(canonical)
}

// AttestAddresses weighs a deed's claimed reads and writes against the aion.
//
// The stone refuses an address that is not canonical, because that much it can
// judge alone; it cannot judge whether the aion declares the address, because it
// holds the stone and not the scripture. Unattested, a deed may therefore claim
// to have written `entities.nonexistent.invented-field`, and an asking about that
// invented fact will answer successfully — the traversal finds a writer, the
// writer reaches a root, and closure is reported over a fact no law could read
// and the authoritative store would have refused.
//
// So the aion is asked here too. Every address a deed claims must be a field the
// summoned aion declares, which is the same standard `State` holds its own writes
// to. Holding the ledger and the store to one standard is the point: were the
// stone laxer than the store, a history could record facts the world cannot
// contain, and a replay would compare a world against a story about a different
// one.
func (s *SummonedRealm) AttestAddresses(read, wrote []string) error {
	for _, claimed := range read {
		if claimed == "world.time" || claimed == spec.SubjectSelfIDPath ||
			claimed == spec.SubjectIncarnationIDPath {
			if !s.catalog.Declares(claimed) {
				return fmt.Errorf("%w: the aion declares no field at %s", ErrUnattestedRoot, claimed)
			}
			continue
		}
		canonical, err := spec.CanonicalAddress(claimed)
		if err != nil {
			return fmt.Errorf("%w: %q is not an address: %w", ErrUnattestedRoot, claimed, err)
		}
		if !s.catalog.Declares(canonical) {
			return fmt.Errorf("%w: the aion declares no field at %s",
				ErrUnattestedRoot, canonical)
		}
	}
	for _, claimed := range wrote {
		canonical, err := spec.CanonicalAddress(claimed)
		if err != nil {
			return fmt.Errorf("%w: %q is not an address: %w", ErrUnattestedRoot, claimed, err)
		}
		if !s.catalog.Declares(canonical) {
			return fmt.Errorf("%w: the aion declares no field at %s", ErrUnattestedRoot, canonical)
		}
	}
	return nil
}

// Attest weighs each claimed root against the summoned aion and the offered
// witness. A single unsupported claim refuses the whole set. This standalone
// form is defense in depth for tests and tooling; Kernel.AttestRoots is the only
// World-authoritative composition because it supplies the private stone itself.
//
// Every unmet condition refuses and none is skipped silently: claims must
// be internally consistent, each root class must be one the aion can
// attest, and an offered inscription witness must actually be able to
// prove the named deeds. A stone no verification replay has entitled
// cannot issue that proof — its Receipt refuses — and Attest must not
// endorse it.
func (s *SummonedRealm) Attest(claims map[spec.EventID]spec.CausalRoot, offered ...InscriptionWitness) (*Attestation, error) {
	attested := &Attestation{roots: make(map[spec.EventID]spec.CausalRoot, len(claims))}
	checkpoint := s.GenesisCheckpoint()
	contentHash := s.ContentHash()
	registry := s.Registry()
	var witness InscriptionWitness
	if len(offered) == 1 {
		witness = offered[0]
	} else if len(offered) > 1 {
		return nil, errors.New("genesis: more than one inscription witness was offered")
	}

	// The claims are weighed in a fixed order so that an aion bearing two faults
	// names the same one every time. A refusal that varied by map iteration would
	// send two readers of one failure to two different places.
	events := make([]spec.EventID, 0, len(claims))
	for event := range claims {
		events = append(events, event)
	}
	sort.Slice(events, func(i, j int) bool { return events[i] < events[j] })

	genesisClaims := 0
	for _, event := range events {
		if claims[event].Class == spec.RootGenesis {
			genesisClaims++
		}
	}
	if genesisClaims > 1 {
		return nil, fmt.Errorf("%w: a world cannot attest %d genesis events",
			ErrUnattestedRoot, genesisClaims)
	}

	for _, event := range events {
		claim := claims[event]
		if claim.EventID != event {
			return nil, fmt.Errorf("%w: the claim at %s names the deed %s",
				ErrUnattestedRoot, event, claim.EventID)
		}
		if err := attestOne(claim, checkpoint, contentHash, registry, witness); err != nil {
			return nil, err
		}
		attested.roots[event] = claim
	}
	return attested, nil
}

// attestOne weighs one claim against the aion.
func attestOne(
	claim spec.CausalRoot,
	checkpoint spec.GenesisCheckpoint,
	contentHash spec.Hash,
	registry ImplementationRegistry,
	witness InscriptionWitness,
) error {
	switch claim.Class {
	case spec.RootGenesis:
		// The aion's own checkpoint is the only genesis there is. A second one
		// would be a second beginning, and a world with two beginnings has no
		// grounded facts, only two competing stories about them.
		if expected := checkpoint.Ref; claim.Provenance != expected {
			return fmt.Errorf("%w: %s claims the genesis %q where the aion bears %q",
				ErrUnattestedRoot, claim.EventID, claim.Provenance, expected)
		}
		receipt, err := witnessedReceipt(witness, claim.EventID)
		if err != nil {
			return err
		}
		if receipt.LedgerPosition != 1 || receipt.WorldTime != checkpoint.At ||
			receipt.ContentHash != contentHash {
			return fmt.Errorf("%w: genesis %s is not the first deed at the checkpoint moment",
				ErrUnwitnessedRoot, claim.EventID)
		}
		return nil

	case spec.RootLaw:
		return attestLaw(claim, registry)

	case spec.RootExternalCause:
		// Nothing inside the aion can vouch for what came from outside it, so
		// provenance is all there is, and it must at least be said.
		if strings.TrimSpace(claim.Provenance) == "" {
			return fmt.Errorf("%w: %s is an external cause bearing no provenance",
				ErrUnattestedRoot, claim.EventID)
		}
		return nil

	case spec.RootResidentWill:
		// A will is a root only once committed, and the commitment is named by
		// the deed it authorised.
		if strings.TrimSpace(claim.Provenance) == "" {
			return fmt.Errorf("%w: %s is a resident will naming no commitment",
				ErrUnattestedRoot, claim.EventID)
		}
		if _, err := witnessedReceipt(witness, claim.EventID); err != nil {
			return err
		}
		if _, err := witnessedReceipt(witness, spec.EventID(claim.Provenance)); err != nil {
			return fmt.Errorf("%w: resident will %s names commitment %s: %v",
				ErrUnwitnessedRoot, claim.EventID, claim.Provenance, err)
		}
		return nil

	default:
		return fmt.Errorf("%w: %s claims the class %q",
			ErrUnattestedRoot, claim.EventID, claim.Class)
	}
}

// attestLaw weighs a declared-law root: the law must be one the aion declares,
// and the provenance must name the implementation it is pinned to.
//
// The provenance is read as `<law-id>@<implementation>`. A law root that named
// only its law would leave the implementation free to change beneath it, and the
// asking would then terminate at "the law did it" while the law's behaviour was
// whatever the current binary happens to do.
func attestLaw(claim spec.CausalRoot, registry ImplementationRegistry) error {
	lawID, implementation, split := strings.Cut(claim.Provenance, "@")
	if !split || strings.TrimSpace(lawID) == "" || strings.TrimSpace(implementation) == "" {
		return fmt.Errorf("%w: %s bears the provenance %q, which is not <law>@<implementation>",
			ErrUnpinnedLaw, claim.EventID, claim.Provenance)
	}

	pinned, bound := registry.Implementation(spec.LawID(lawID))
	if !bound {
		return fmt.Errorf("%w: %s names the law %q, which the aion does not declare",
			ErrUnattestedRoot, claim.EventID, lawID)
	}
	if pinned != implementation {
		return fmt.Errorf("%w: %s names the implementation %q where the law %q is pinned to %q",
			ErrUnpinnedLaw, claim.EventID, implementation, lawID, pinned)
	}
	return nil
}

func witnessedReceipt(witness InscriptionWitness, event spec.EventID) (spec.InscriptionReceipt, error) {
	if witness == nil {
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: %s", ErrUnwitnessedRoot, event)
	}
	receipt, err := witness.Receipt(event)
	if err != nil {
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: %s: %w", ErrUnwitnessedRoot, event, err)
	}
	if err := receipt.Sanctify(); err != nil || receipt.EventID != event {
		return spec.InscriptionReceipt{}, fmt.Errorf("%w: %s bears no valid receipt", ErrUnwitnessedRoot, event)
	}
	return receipt, nil
}
