package resident

// This file projects one recorded denial into the answer an operator may read.
//
// The traversal in chronos proves that the deed stands, what it read, and what
// it descends from. This file adds the part the stone does not interpret: the
// denial payload. It knows the two shapes a denied deed can carry and refuses
// anything else. A resident-prayer denial records a prayer, a closed reason
// class, and the law that refused it. A boundary admission denial records a
// submission request and a free-text admission decision; that is a different
// tier with different material, and it is refused here rather than dressed in
// fields it does not have.
//
// The answer keeps three sentences apart. The reason is the recorded class and
// law. The authority is the ancestry the walk reached, ending at attested
// roots. The effect is nothing: a denial writes no fact, and the answer carries
// an empty write set rather than an omitted one.
//
// It never names a guard, a clause, or a condition. The executor's guard string
// is discarded before the deed is carved, and a false declared invariant sets a
// class without a clause index. A contract that promised the failing condition
// would be inventing history, even when the arithmetic looks obvious.

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

// RefusalTier names which kind of recorded refusal an answer explains. Only the
// adjudicated prayer tier has a journal record this package can answer from; the
// pre-admission tier is a channel-local submission rejection with no world deed.
type RefusalTier string

const (
	// RefusalPrayer is an adjudicated denial whose payload carries the exact
	// prayer, the closed reason class, and the law that refused it.
	RefusalPrayer RefusalTier = "prayer"
)

// RefusalCause is one step of the answer's ancestry in its wire shape.
// chronos.Cause carries the same facts but no JSON tags; this type keeps the
// answer's field names stable.
type RefusalCause struct {
	Event  spec.EventID      `json:"event"`
	Origin spec.IntentOrigin `json:"origin"`
	Depth  int               `json:"depth"`
	Root   spec.RootClass    `json:"root,omitempty"`
}

// Refusal is the authoritative explanation of one recorded denial.
//
// Every field is read from the verified stone or the aion that attests it. The
// answer carries no model text, no counterfactual, and no failing guard: the
// journal records a class and a law, not the condition that produced them.
type Refusal struct {
	Event     spec.EventID        `json:"event"`
	Position  spec.LedgerPosition `json:"position"`
	WorldTime spec.WorldMoment    `json:"world_time"`
	Type      string              `json:"type"`
	Origin    spec.IntentOrigin   `json:"origin"`
	Tier      RefusalTier         `json:"tier"`

	// PrayerID, VerbID, and RequestedAt are the prayer's identity, not the
	// host's submission identity. The journal does not carry the latter.
	PrayerID    spec.PrayerID    `json:"prayer_id,omitempty"`
	VerbID      spec.VerbID      `json:"verb_id,omitempty"`
	RequestedAt spec.WorldMoment `json:"requested_at"`

	// ReasonClass is one of the six closed denial words. LawID is the law that
	// refused; neither is a guard and neither is a counterfactual.
	ReasonClass string     `json:"reason_class,omitempty"`
	LawID       spec.LawID `json:"law_id,omitempty"`

	// Reads are the facts that decided the denial, each with its actual writer.
	Reads []chronos.ReadWitness `json:"reads"`

	// Writes is always empty for a refusal. It is an empty array, not an
	// omitted field: the effect of a denial is nothing, and the answer says so.
	Writes []string `json:"writes"`

	// Causes and Roots are the deed's authority, not its reason. The reason is
	// the recorded class; the ancestry says on whose authority the attempt was
	// made.
	Causes []RefusalCause    `json:"causes"`
	Roots  []spec.CausalRoot `json:"roots"`

	// StateUnchanged is a consistency cross-check, not the discriminator. A
	// refusal is identified by Type=denied and an empty write set; the seal
	// equality catches a torn or rewritten history.
	StateUnchanged bool `json:"state_unchanged"`
}

// Errors a refusal projection raises. Each is a refusal to answer partially.
var (
	// ErrNotARefusal is raised when the deed is not a recorded denial.
	ErrNotARefusal = errors.New("resident: the deed is not a recorded denial")

	// ErrRefusalWrites is raised when a denial bears writes. A refusal changes
	// nothing; a denial that wrote is a torn record.
	ErrRefusalWrites = errors.New("resident: a recorded denial wrote facts")

	// ErrUnsealedRefusal is raised when a denial bears no checkpoint seal, so
	// its state consistency cannot be checked.
	ErrUnsealedRefusal = errors.New("resident: the denial bears no checkpoint seal")

	// ErrTornRefusal is raised when the denial's recorded parts disagree: its
	// prayer does not name its own run, moment, or origin, its cause is not in
	// its closure, its checkpoint names another deed, or its seals differ.
	ErrTornRefusal = errors.New("resident: the denial's recorded parts disagree")

	// ErrBoundaryRefusal is raised for a boundary admission denial. That tier
	// carries a submission request and a free-text decision, not a prayer and a
	// law; normalising it into this answer would fabricate both.
	ErrBoundaryRefusal = errors.New("resident: boundary admission denials carry no resident prayer or law")

	// ErrMalformedRefusal is raised when the denial payload is neither a
	// resident-prayer denial nor a boundary denial, or when a prayer-shaped
	// payload fails the covenant that declares it.
	ErrMalformedRefusal = errors.New("resident: the denial payload is not a supported refusal shape")

	// ErrUnknownRefusalAddress is raised when an address names no recorded
	// outcome. The journal addresses adjudicated prayers by prayer identity;
	// the host's submission identity is not in the history.
	ErrUnknownRefusalAddress = errors.New("resident: no recorded outcome matches this address")

	// ErrAmbiguousRefusalAddress is raised when one address names more than one
	// recorded outcome. A correspondence that is not unique is not a
	// correspondence.
	ErrAmbiguousRefusalAddress = errors.New("resident: the address names more than one recorded outcome")
)

// refusalPayload is the union of the two shapes a denied deed may carry. The
// two are distinguished by which half is present; a payload carrying both is
// torn and a payload carrying neither is unsupported.
type refusalPayload struct {
	Prayer    spec.Prayer             `json:"prayer"`
	Reason    string                  `json:"reason"`
	LawID     spec.LawID              `json:"law_id"`
	RequestID string                  `json:"request_id"`
	Decision  *spec.AdmissionDecision `json:"decision"`
}

// RefusalFor projects one event-addressed answer into a refusal answer.
//
// It refuses rather than returns a partial answer at every unmet condition: the
// answer must describe a denial, the denial must have written nothing, its
// payload must be one supported shape, its prayer must agree with the deed's own
// run, moment, and origin, its cause must stand in its closure, and its state
// seals must agree. The caller must supply a successful answer from the
// verified-history and attested-authority gates, normally Runtime.WhyEvent.
// These local consistency checks do not establish authority for a hand-built
// DeedWhy; this function only projects the already-grounded answer.
func RefusalFor(answer *chronos.DeedWhy) (Refusal, error) {
	if answer == nil || answer.Deed.Event.EventID == "" {
		return Refusal{}, fmt.Errorf("%w: the answer names no deed", ErrMalformedRefusal)
	}
	deed := answer.Deed
	if deed.Event.Type != "denied" {
		return Refusal{}, fmt.Errorf("%w: %s is %q", ErrNotARefusal, deed.Event.EventID, deed.Event.Type)
	}
	if deed.Event.LedgerPosition == 0 {
		return Refusal{}, fmt.Errorf("%w: %s bears no ledger position", ErrTornRefusal, deed.Event.EventID)
	}
	if len(deed.Wrote) != 0 {
		return Refusal{}, fmt.Errorf("%w: %s wrote %d facts", ErrRefusalWrites, deed.Event.EventID, len(deed.Wrote))
	}

	var payload refusalPayload
	if err := json.Unmarshal(deed.Event.Payload, &payload); err != nil {
		return Refusal{}, fmt.Errorf("%w: %s carries an unreadable payload: %v",
			ErrMalformedRefusal, deed.Event.EventID, err)
	}
	payloadHash, err := spec.CanonicalDigest(deed.Event.Payload)
	if err != nil || payloadHash != deed.Event.PayloadHash {
		return Refusal{}, fmt.Errorf("%w: %s payload does not match its seal",
			ErrTornRefusal, deed.Event.EventID)
	}
	boundary := payload.Decision != nil || payload.RequestID != ""
	prayerShaped := payload.Prayer.IntentID != "" || payload.Reason != "" || payload.LawID != ""
	switch {
	case boundary && prayerShaped:
		return Refusal{}, fmt.Errorf("%w: %s carries both a prayer denial and a boundary decision",
			ErrMalformedRefusal, deed.Event.EventID)
	case boundary:
		return Refusal{}, fmt.Errorf("%w: %s", ErrBoundaryRefusal, deed.Event.EventID)
	case !prayerShaped:
		return Refusal{}, fmt.Errorf("%w: %s carries neither a prayer denial nor a boundary decision",
			ErrMalformedRefusal, deed.Event.EventID)
	}
	if payload.Prayer.IntentID == "" || payload.Reason == "" || payload.LawID == "" {
		return Refusal{}, fmt.Errorf("%w: %s is missing the prayer, reason, or law",
			ErrMalformedRefusal, deed.Event.EventID)
	}
	if err := payload.Prayer.Sanctify(); err != nil {
		return Refusal{}, fmt.Errorf("%w: %s carries an invalid prayer: %v",
			ErrMalformedRefusal, deed.Event.EventID, err)
	}
	if err := genesis.DenialReason(payload.Reason).Sanctify(); err != nil {
		return Refusal{}, fmt.Errorf("%w: %s carries an unknown reason: %v",
			ErrMalformedRefusal, deed.Event.EventID, err)
	}
	if payload.Prayer.RunID != deed.Event.RunID ||
		payload.Prayer.RequestedAt != deed.Event.WorldTime ||
		payload.Prayer.Origin != deed.Event.Origin {
		return Refusal{}, fmt.Errorf("%w: %s prayer run/moment/origin does not match its deed",
			ErrTornRefusal, deed.Event.EventID)
	}
	if deed.Cause == "" || deed.Cause == deed.Event.EventID ||
		!causeIsParent(deed.Cause, deed.Event.CausalParents) ||
		!causeStandsIn(deed.Cause, answer.Causes) {
		return Refusal{}, fmt.Errorf("%w: %s names cause %q outside its own parented closure",
			ErrTornRefusal, deed.Event.EventID, deed.Cause)
	}
	if deed.Checkpoint == nil {
		return Refusal{}, fmt.Errorf("%w: %s", ErrUnsealedRefusal, deed.Event.EventID)
	}
	if deed.Checkpoint.EventID != deed.Event.EventID ||
		deed.Checkpoint.LedgerPosition != deed.Event.LedgerPosition ||
		deed.Checkpoint.WorldTime != deed.Event.WorldTime {
		return Refusal{}, fmt.Errorf("%w: %s checkpoint names another deed or moment",
			ErrTornRefusal, deed.Event.EventID)
	}
	unchanged := deed.Event.PrevStateHash == deed.Checkpoint.StateHash
	if !unchanged {
		return Refusal{}, fmt.Errorf("%w: %s seals disagree: prior %s, checkpoint %s",
			ErrTornRefusal, deed.Event.EventID, deed.Event.PrevStateHash, deed.Checkpoint.StateHash)
	}

	refusal := Refusal{
		Event:          deed.Event.EventID,
		Position:       deed.Event.LedgerPosition,
		WorldTime:      deed.Event.WorldTime,
		Type:           deed.Event.Type,
		Origin:         deed.Event.Origin,
		Tier:           RefusalPrayer,
		PrayerID:       payload.Prayer.IntentID,
		VerbID:         payload.Prayer.VerbID,
		RequestedAt:    payload.Prayer.RequestedAt,
		ReasonClass:    payload.Reason,
		LawID:          payload.LawID,
		Reads:          make([]chronos.ReadWitness, 0, len(answer.Reads)),
		Writes:         make([]string, 0),
		Causes:         make([]RefusalCause, 0, len(answer.Causes)),
		Roots:          make([]spec.CausalRoot, 0, len(answer.Roots)),
		StateUnchanged: unchanged,
	}
	refusal.Reads = append(refusal.Reads, answer.Reads...)
	refusal.Roots = append(refusal.Roots, answer.Roots...)
	for _, cause := range answer.Causes {
		refusal.Causes = append(refusal.Causes, RefusalCause{
			Event: cause.Event, Origin: cause.Origin, Depth: cause.Depth, Root: cause.Root,
		})
	}
	return refusal, nil
}

// causeIsParent answers whether one event stands among a deed's direct causal
// parents. The kernel appends the authority link to the parent set, so a cause
// that is not a parent is a torn record.
func causeIsParent(event spec.EventID, parents []spec.EventID) bool {
	for _, parent := range parents {
		if parent == event {
			return true
		}
	}
	return false
}

// causeStandsIn answers whether one event appears among the reached causes.
func causeStandsIn(event spec.EventID, causes []chronos.Cause) bool {
	for _, cause := range causes {
		if cause.Event == event {
			return true
		}
	}
	return false
}

// DenialEventFor resolves one journal address to the deed it names.
//
// An event id addresses that exact deed, whatever its type; the traversal then
// refuses a deed that is not a denial, so a granted or error event is answered
// with the refusal that fits it. A prayer id addresses the one recorded outcome
// whose payload echoes that exact prayer identity. Zero matches and more than
// one match both refuse. A submission RequestID is not a journal address: the
// history records prayer identity, not submission identity, and this resolver
// says so rather than guessing a correspondence.
func DenialEventFor(history []chronos.AionDecree, address string) (spec.EventID, error) {
	if address == "" {
		return "", fmt.Errorf("%w: empty address", ErrUnknownRefusalAddress)
	}
	for _, deed := range history {
		if string(deed.Event.EventID) == address {
			return deed.Event.EventID, nil
		}
	}

	denied := make([]spec.EventID, 0, 1)
	granted := make([]spec.EventID, 0, 1)
	for _, deed := range history {
		if deed.Event.Type != "granted" && deed.Event.Type != "denied" {
			continue
		}
		var payload struct {
			Prayer spec.Prayer `json:"prayer"`
		}
		if err := json.Unmarshal(deed.Event.Payload, &payload); err != nil {
			continue
		}
		if string(payload.Prayer.IntentID) != address {
			continue
		}
		if deed.Event.Type == "denied" {
			denied = append(denied, deed.Event.EventID)
		} else {
			granted = append(granted, deed.Event.EventID)
		}
	}

	switch {
	case len(denied) == 1 && len(granted) == 0:
		return denied[0], nil
	case len(denied) == 0 && len(granted) == 1:
		return "", fmt.Errorf("%w: prayer %q was granted; no denial stands for it",
			ErrNotARefusal, address)
	case len(denied) == 0 && len(granted) == 0:
		return "", fmt.Errorf("%w: %q; the journal addresses adjudicated prayers by prayer identity, not submission identity",
			ErrUnknownRefusalAddress, address)
	default:
		return "", fmt.Errorf("%w: prayer %q has %d denied and %d granted outcomes",
			ErrAmbiguousRefusalAddress, address, len(denied), len(granted))
	}
}
