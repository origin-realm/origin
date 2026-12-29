package kernel

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

func (r *Runtime) recoverUnansweredTail(stone *chronos.Ledger, verification *chronos.Verification) (*chronos.Verification, error) {
	head, _ := r.kernel.stone.HeadDeed()
	if head.Event.EventID != verification.Divergence.Event {
		switch {
		case r.materialization != nil || strings.HasPrefix(head.Event.Type, "materialization."):
			return nil, fmt.Errorf("interrupted materialization (%s); the unanswered request is not the final verse", head.Event.Type)
		case head.Event.Type == "entropy.drawn":
			return nil, errors.New("interrupted entropy draw; the unanswered request is not the final verse")
		default:
			if _, count := r.unconsumedCauses(); count > 1 {
				return nil, fmt.Errorf("%d requests lack decisions; the first is at position %d", count, verification.Divergence.Position)
			}
			return nil, fmt.Errorf("the unanswered request is in the middle at position %d", verification.Divergence.Position)
		}
	}
	return stone.RecoverVerifiedTail(verification, r.adjudicateRecoveredTail)
}

// adjudicateRecoveredTail runs the normal post-request code only on the
// replay's private in-memory stone. No write can escape if validation, the
// selected law, or admission of the resumed moment fails.
func (r *Runtime) adjudicateRecoveredTail(cause chronos.AionDecree) (chronos.AionDecree, chronos.AionReferee, error) {
	var input struct {
		Prayer spec.Prayer `json:"prayer"`
	}
	if err := json.Unmarshal(cause.Event.Payload, &input); err != nil {
		return chronos.AionDecree{}, nil, fmt.Errorf("reading the verified request: %w", err)
	}
	prayer := input.Prayer
	if err := r.validateRecoveryMoment(prayer, cause.Event.LedgerPosition); err != nil {
		return chronos.AionDecree{}, nil, err
	}
	before := r.kernel.stone.DeedCount()
	r.replay = false
	defer func() { r.replay = true }()
	if err := r.finishRecoveredPrayer(prayer, cause.Event.EventID); err != nil {
		return chronos.AionDecree{}, nil, err
	}
	if err := r.requireResumeMomentAdmission(); err != nil {
		return chronos.AionDecree{}, nil, err
	}
	deeds := r.kernel.stone.DeedsFrom(before)
	if len(deeds) != 1 || deeds[0].Checkpoint == nil {
		return chronos.AionDecree{}, nil, errors.New("recovery did not produce exactly one decision")
	}
	decision := deeds[0]
	decision.Event.LedgerPosition = 0
	decision.Checkpoint.LedgerPosition = 0
	return decision, kernelReferee{realm: r.realm, state: r.kernel.state}, nil
}

func (r *Runtime) validateRecoveryMoment(prayer spec.Prayer, position spec.LedgerPosition) error {
	if err := r.requireOrderable(); err != nil {
		return err
	}
	clock := r.declaration.Time.Clock
	moment := prayer.RequestedAt
	if moment < clock.Start || moment > clock.End || position <= 1 {
		return fmt.Errorf("request has no valid resumed moment at %d", moment)
	}
	_, prior := r.kernel.stone.CarvedEventWindow(position-1, position-1)
	previous := prior[0]
	if previous.Type == "administration.genesis" {
		if moment != clock.Start {
			return fmt.Errorf("request's moment %d skips clock start %d", moment, clock.Start)
		}
		return nil
	}
	if moment < previous.WorldTime || moment-previous.WorldTime > 1 {
		return fmt.Errorf("request's moment %d does not follow moment %d", moment, previous.WorldTime)
	}
	requests := []recoveryRequest{{prayer.IntentID, prayer.Origin, position}}
	for place := position - 1; place > 0 && previous.WorldTime == moment; place-- {
		if strings.HasPrefix(previous.Type, "prayer.") {
			var earlier struct {
				Prayer spec.Prayer `json:"prayer"`
			}
			if err := json.Unmarshal(previous.Payload, &earlier); err != nil {
				return fmt.Errorf("reading a preceding request: %w", err)
			}
			requests = append(requests, recoveryRequest{earlier.Prayer.IntentID, earlier.Prayer.Origin, place})
		}
		_, prior = r.kernel.stone.CarvedEventWindow(place-1, place-1)
		if len(prior) == 0 {
			break
		}
		previous = prior[0]
	}
	slices.Reverse(requests)
	return validateRecoveryPrayerOrder(moment, requests)
}

type recoveryRequest struct {
	id       spec.PrayerID
	origin   spec.IntentOrigin
	position spec.LedgerPosition
}

// Validate each prefix in ledger order so a later bad request cannot hide
// the first one that made completion impossible.
func validateRecoveryPrayerOrder(moment spec.WorldMoment, requests []recoveryRequest) error {
	seen := make(map[spec.PrayerID]struct{}, len(requests))
	var reserved []spec.PrayerID
	var priorRank int
	var first, last spec.PrayerID
	var high, low, roomBefore uint64
	var boundedBefore bool
	var nulSuffixStart int
	t := uint64(moment)
	for _, request := range requests {
		rank := originRank[request.origin]
		if _, duplicate := seen[request.id]; duplicate || rank < priorRank {
			return fmt.Errorf("request %q at ledger position %d violates ordered prayer admission at moment %d", request.id, request.position, moment)
		}
		seen[request.id] = struct{}{}
		priorRank = rank
		if request.origin != spec.OriginResidentWill {
			if rank < originRank[spec.OriginResidentWill] {
				reserved = append(reserved, request.id)
			}
			continue
		}
		if high == 0 {
			first, last = request.id, request.id
			high = 1
			slices.Sort(reserved)
			nulSuffixStart = len(strings.TrimRight(string(first), "\x00"))
			roomBefore, boundedBefore = recoveryIDSlots("", first, nulSuffixStart, reserved)
			continue
		}
		valid := true
		switch {
		case low == 0 && request.id > last:
			high++
			// Until the first descent, all visible IDs are in the high
			// segment. At t >= high, a group of size t needs no rotation;
			// otherwise every group is larger than t and needs t IDs below first.
			valid = t >= high || !boundedBefore || roomBefore >= t
		case request.id >= first || (low > 0 && request.id < last):
			valid = false
		default:
			low++
			room, bounded := recoveryIDSlots(request.id, first, nulSuffixStart, reserved)
			valid = canFinishResidentWrap(t, high, low, room, bounded)
		}
		if !valid {
			return fmt.Errorf("request %q at ledger position %d violates resident ID order at moment %d: follows %q",
				request.id, request.position, moment, last)
		}
		last = request.id
	}
	return nil
}

// The nonempty string IDs in (lower, upper) are finite only when upper
// extends lower with NULs alone. Then they are exactly those proper prefixes
// of upper longer than lower. Otherwise NUL extensions give infinitely many
// IDs. Earlier origins may already have claimed IDs in the finite interval.
func recoveryIDSlots(lower, upper spec.PrayerID, nulSuffixStart int, reserved []spec.PrayerID) (uint64, bool) {
	if len(lower) < nulSuffixStart || !strings.HasPrefix(string(upper), string(lower)) {
		return 0, false
	}
	start, found := slices.BinarySearch(reserved, lower)
	if found {
		start++
	}
	end, _ := slices.BinarySearch(reserved, upper)
	return uint64(len(upper) - len(lower) - 1 - (end - start)), true
}

// After the first descent the size of the high segment is fixed. A witness
// must have low <= rotation <= low+room and t % (high+rotation) == rotation.
func canFinishResidentWrap(t, high, low, room uint64, bounded bool) bool {
	if low > t {
		return false
	}
	if !bounded || room >= t-low {
		// Choose rotation=t: the full group is larger than t. There is
		// no need to represent its size (high+t) in a WorldMoment.
		return true
	}
	for rotation := low; rotation <= low+room; rotation++ {
		if high > t-rotation {
			return false // All remaining candidate group sizes exceed t.
		}
		if t%(high+rotation) == rotation {
			return true
		}
	}
	return false
}

func (r *Runtime) finishRecoveredPrayer(prayer spec.Prayer, cause spec.EventID) error {
	if prayer.Origin == spec.OriginBoundary {
		standing, err := r.prayerStanding(prayer)
		if err != nil {
			return err
		}
		if err := r.executor.ValidatePrayer(prayer, *standing, prayer.RequestedAt); err != nil {
			return err
		}
		request, err := boundaryRequest(prayer)
		if err != nil {
			return err
		}
		if _, decided := r.kernel.RecordedAdmission(request.RequestID); decided {
			return fmt.Errorf("boundary admission %q already has a decision", request.RequestID)
		}
		err = r.stageBoundaryDecision(prayer, cause, request)
		if err == nil {
			_, err = r.commitPrepared(r.pending.deed)
		}
		if err != nil {
			return fmt.Errorf("boundary admission %q: %w", request.RequestID, err)
		}
		return nil
	}
	if err := r.prevalidatePrayer(prayer); err != nil {
		return err
	}
	law := r.lawsByVerb[prayer.VerbID]
	if prayer.Origin == spec.OriginWorldDriver || prayer.Origin == spec.OriginResidentWill {
		streams, err := r.entropyForPrayer(prayer, law)
		if err != nil {
			return err
		}
		if len(streams) != 0 {
			return fmt.Errorf("law %q requires an entropy draw; recovery cannot complete that sequence", law.LawID)
		}
		path, demanded, err := r.causallyDemandedMissing(prayer)
		if err != nil {
			return fmt.Errorf("law %q checking materialization: %w", law.LawID, err)
		}
		if demanded {
			return fmt.Errorf("law %q requires materialization of %q; recovery cannot complete that sequence", law.LawID, path)
		}
	}
	stage, err := r.stagePrayerAdjudication(prayer, cause, false)
	if err == nil {
		_, err = r.commitPrepared(r.pending.deed)
	}
	if err != nil {
		return fmt.Errorf("law %q at %s: %w", law.LawID, stage, err)
	}
	return nil
}
