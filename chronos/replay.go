package chronos

// This file re-executes a history and demands that it come out the same.
//
// There is already a reconstruction in tekton/inspector, and it is kept, but it
// proves something weaker than it appears to. It walks the carved deeds and
// applies the deltas they recorded, so whatever the world once computed, the
// reconstruction computes again — including a mistake. A ledger that stored a
// wrong delta reconstructs to the same wrong state and reports agreement. That
// is useful for inspection and worthless as proof.
//
// Verification replay begins from the scripture instead. Given the exact content
// hash and the genesis checkpoint, it re-runs the pinned deterministic
// declarations and compares what it computes against what was carved: entropy
// first, then the event, then the percepts, then the canonical state at every
// checkpoint. It stops at the first divergence, and it names it.
//
// The order of those comparisons is required. Entropy is compared before
// anything else because an entropy mismatch explains every later divergence.
// Reporting a state mismatch first would send the reader to a law that may
// have behaved correctly. For the
// same reason the event is compared before it is applied: applying a deed that
// does not match and then comparing state would report the divergence one step
// late, at a checkpoint, having already corrupted what the next step compares.

import (
	"errors"
	"fmt"
	"strings"

	"github.com/origin-realm/origin/proto/spec"
)

// Divergence names the first disagreement between a carved history and its
// re-execution. It is a value rather than an error string because a replay's
// answer is evidence: it must say where, in what, and what the two sides held,
// so that the reader can act without re-running anything.
type Divergence struct {
	// Position is the place in the stone at which the two histories parted.
	Position spec.LedgerPosition

	// Event names the deed being re-executed when they parted.
	Event spec.EventID

	// Aspect names what disagreed: entropy, event, percept, or state.
	Aspect string

	// Detail names the exact field or address.
	Detail string

	// Carved is what the stone bears; Recomputed is what the re-execution
	// produced. Both are rendered canonically so that the comparison a reader
	// makes by eye is the comparison the replay made.
	Carved     string
	Recomputed string
}

// Error renders a divergence as the failure it is.
func (d Divergence) Error() string {
	return fmt.Sprintf("chronos: at place %d, deed %s: the %s diverges at %s: the stone bears %s, the replay computed %s",
		d.Position, d.Event, d.Aspect, d.Detail, d.Carved, d.Recomputed)
}

// The aspects a replay compares, in the order it compares them. The last,
// the unconsumed cause, is not a comparison between two computations: it is
// checked once after the loop, when every deed has already compared equal.
const (
	AspectEntropy = "entropy audit"
	AspectEvent   = "event"
	AspectPercept = "percept"
	AspectState   = "canonical state"
	AspectCause   = "unconsumed cause"
)

// ErrScriptureDiffers is raised before any deed is re-executed, when the aion
// handed to the replay is not the aion the history was made under. Comparing two
// histories governed by different scripture would be comparing incomparable
// things, and every later divergence would be an artefact of the mismatch.
var ErrScriptureDiffers = errors.New("chronos: the replay's scripture is not the history's")

// ErrNothingToVerify refuses a replay of an empty stone. A verification that
// compared no deeds would answer exactly as one that compared many, so the
// caller could not tell proof from an empty ledger it never noticed loading.
var ErrNothingToVerify = errors.New("chronos: the stone bears no deed to verify")

// Verification is the outcome of a replay: what was compared, and where it
// parted if it parted.
type Verification struct {
	// Only a successful replay can mint this in-process snapshot identity.
	// Public report fields are descriptive and cannot authorize adoption.
	stone            *Ledger
	snapshotRevision uint64
	unansweredTail   *verifiedUnansweredTail
	// Aion and ContentHash name the scripture the replay ran under.
	ContentHash spec.Hash

	// Deeds is how many carved deeds were re-executed and found equal.
	Deeds int

	// Checkpoints is how many checkpoints were compared and found equal.
	Checkpoints int

	// Draws is how many entropy lots were compared and found equal.
	Draws int

	// Divergence is the first disagreement, or nil when the history verified.
	Divergence *Divergence
}

// Verified reports whether the history re-executed identically under its
// sealed scripture. For protocol 0.1.0 through 0.1.5 this reproduces the
// historical lifecycle records; it does not retroactively prove guard reads
// those versions did not record. Protocol 0.1.6 records those reads.
func (v Verification) Verified() bool { return v.Divergence == nil }

// Reexecutor is what a replay needs from the world in order to re-execute it.
//
// The replay owns the comparing and owns nothing else. It does not know how a
// law computes, how a percept is rendered, or how state is kept; those belong to
// the kernel, and a replay that reimplemented them would be comparing the
// kernel against a second kernel written by whoever wrote the replay. The two
// would drift, and the drift would be reported as a divergence in the world.
//
// So the world is asked, through this interface, to do again what it did — and
// the replay's whole contribution is that it refuses to take the answer on
// faith.
type Reexecutor interface {
	// Scripture names the content hash the runtime was summoned from.
	Scripture() spec.Hash

	// Consecrate lays the genesis checkpoint into a fresh authoritative state.
	Consecrate(checkpoint spec.GenesisCheckpoint) error

	// Reexecute computes one carved deed again without advancing authoritative
	// state or consulting what the deed recorded as its outcome. It answers the
	// deed it would have carved and the lots it would have consumed, while
	// retaining the candidate transition for Percepts, Checkpoint, and Commit.
	//
	// The carved deed is passed because a replay must supply the committed
	// inputs it may not regenerate — a resident's Will, a boundary admission,
	// an administrative act. Cognition is never re-run: a model asked twice
	// answers twice, and a history that depended on the second answer was never
	// verifiable. What the implementation must not do is copy the carved
	// outcome into its answer; that would make every verification vacuous.
	Reexecute(carved AionDecree) (AionDecree, error)

	// Commit makes the already-compared pending transition authoritative.
	// Commit follows entropy, deed, percept, and checkpoint equality so
	// replay never applies a divergent event.
	Commit(carved AionDecree) error

	// Percepts renders what each subject perceived after the deed, so the
	// delivery may be compared.
	Percepts(carved AionDecree) (map[string]any, error)

	// Checkpoint renders the authoritative state canonically, with its seal.
	Checkpoint() ([]byte, spec.Hash, error)

	// EntropyPosition reports how far into its streams this runtime has drawn.
	// Two runtimes holding identical state at different stream positions will
	// diverge at the next draw, so the position is compared at every checkpoint
	// rather than waited for.
	EntropyPosition() uint64

	// UnconsumedCause names the first prayer cause the replayed history
	// leaves unanswered — a prayer no later deed names as its cause. The
	// world answers every prayer it carves, so a stone holding an
	// unanswered prayer records a run that died between the cause and its
	// adjudication — and that history is not complete, however faithfully
	// it re-executed.
	UnconsumedCause() (spec.EventID, bool)
}

// UnconsumedCauses reports the first prayer with no decision and the number
// of such prayers across the retained ledger. It reads one snapshot in
// inscription order without copying payloads or percepts.
func (l *Ledger) UnconsumedCauses() (first spec.EventID, count int) {
	l.seal.RLock()
	defer l.seal.RUnlock()

	answered := make(map[spec.EventID]struct{}, len(l.deeds))
	for index := range l.deeds {
		deed := &l.deeds[index]
		if deed.Cause != "" && (deed.Event.Type == "granted" || deed.Event.Type == "denied" || deed.Event.Type == "error") {
			answered[deed.Cause] = struct{}{}
		}
	}
	for index := range l.deeds {
		event := &l.deeds[index].Event
		if !strings.HasPrefix(event.Type, "prayer.") {
			continue
		}
		if _, consumed := answered[event.EventID]; !consumed {
			if count == 0 {
				first = event.EventID
			}
			count++
		}
	}
	return first, count
}

// Verify re-executes every carved deed of this ledger against a fresh runtime
// and reports the first divergence.
//
// The runtime must be fresh. A replay run against the runtime that made the
// history would compare a world against itself and pass unconditionally, which
// is the most comfortable possible failure and the least useful.
func (l *Ledger) Verify(runtime Reexecutor, checkpoint spec.GenesisCheckpoint) (*Verification, error) {
	deeds, revision := l.replaySnapshot()

	// A replay of nothing must not report proof of anything.
	//
	// Verifying an empty stone would succeed by comparing no deeds, and the
	// caller would receive the same answer it receives for a history that
	// genuinely re-executed. That is the most dangerous shape a passing result
	// can take: it is indistinguishable from success and it is achieved by
	// pointing the replay at the wrong ledger, or at one that failed to load.
	// So emptiness is a refusal, not a verdict.
	if len(deeds) == 0 {
		return nil, ErrNothingToVerify
	}

	verification := &Verification{ContentHash: runtime.Scripture()}

	// The scripture is compared before anything is re-executed. This is the one
	// comparison whose failure is not a divergence but a refusal: the replay was
	// asked the wrong question.
	for _, deed := range deeds {
		if deed.Event.AionContentHash != runtime.Scripture() {
			return nil, fmt.Errorf("%w: the stone bears %s, the replay was summoned from %s",
				ErrScriptureDiffers, deed.Event.AionContentHash, runtime.Scripture())
		}
	}

	if err := runtime.Consecrate(checkpoint); err != nil {
		return nil, fmt.Errorf("chronos: the replay cannot be consecrated: %w", err)
	}

	var lastRecomputed AionDecree
	for _, carved := range deeds {
		recomputed, err := runtime.Reexecute(carved)
		if err != nil {
			return nil, fmt.Errorf("chronos: re-executing %s failed: %w", carved.Event.EventID, err)
		}

		// Entropy first: a divergence here explains every later one.
		if divergence := compareEntropy(carved, recomputed); divergence != nil {
			verification.Divergence = divergence
			return verification, nil
		}
		if carved.Event.Type == "entropy.drawn" {
			verification.Draws++
		}

		// Then the deed itself, before it is applied.
		if divergence := compareDeed(carved, recomputed); divergence != nil {
			verification.Divergence = divergence
			return verification, nil
		}
		// Then what the world revealed of it.
		if divergence, err := comparePercepts(runtime, carved); err != nil {
			return nil, err
		} else if divergence != nil {
			verification.Divergence = divergence
			return verification, nil
		}

		// Then the state, when this deed was a checkpoint.
		if carved.Checkpoint != nil {
			divergence, err := compareCheckpoint(runtime, carved)
			if err != nil {
				return nil, err
			}
			if divergence != nil {
				verification.Divergence = divergence
				return verification, nil
			}
			verification.Checkpoints++
		}

		// Authority advances only after every comparison for this
		// deed agrees. The next Reexecute therefore begins from verified state.
		if err := runtime.Commit(carved); err != nil {
			return nil, fmt.Errorf("chronos: committing verified deed %s failed: %w",
				carved.Event.EventID, err)
		}
		verification.Deeds++
		lastRecomputed = recomputed
	}

	// A complete history never leaves a bare cause, wherever it stands. Every
	// prayer the world carves is answered by a decree, a denial, or an error,
	// not an intermediate audit or materialization. An unanswered prayer
	// records a run that died between the cause and its answer. The loop above
	// compared every deed it met and agreed with all of them, so the
	// bare cause is not a divergence between two computations; it is the
	// history itself stopping where the world's promise says no complete
	// history may stop.
	if cause, orphaned := runtime.UnconsumedCause(); orphaned {
		var orphanedDeed AionDecree
		for _, deed := range deeds {
			if deed.Event.EventID == cause {
				orphanedDeed = deed
				break
			}
		}
		verification.Divergence = &Divergence{
			Position:   orphanedDeed.Event.LedgerPosition,
			Event:      cause,
			Aspect:     AspectCause,
			Detail:     "the stone holds a prayer no later deed answered",
			Carved:     string(orphanedDeed.Event.Type),
			Recomputed: "no consuming deed follows",
		}
		if orphanedDeed.Event.EventID == deeds[len(deeds)-1].Event.EventID {
			// This records a comparison, not authority to use an incomplete
			// history. The owned writer may independently finish this one cause.
			verification.unansweredTail = &verifiedUnansweredTail{
				stone: l, revision: revision, cause: lastRecomputed,
			}
		}
		return verification, nil
	}

	// The runtime fact is set only here, in this process's memory, after
	// every deed re-executed without divergence. Raised bytes become
	// history at this word; nothing on disk can write it.
	if err := l.markHistoryVerified(revision); err != nil {
		return nil, err
	}
	verification.stone = l
	verification.snapshotRevision = revision
	return verification, nil
}
