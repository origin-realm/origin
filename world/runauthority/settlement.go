package runauthority

import (
	"context"
	"encoding/json"
	"errors"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

type issuedCut struct {
	Cut     bridge.Cut         `json:"cut"`
	Drive   bridge.DriveReport `json:"drive"`
	Intents []intentVerdict    `json:"intents"`
}

type intentVerdict struct {
	ID       string         `json:"intent_id"`
	Status   string         `json:"status"`
	Evidence *bridge.Anchor `json:"evidence"`
}

func (verdict intentVerdict) valid() bool {
	switch verdict.Status {
	case bridge.AdmissionRefused:
		return verdict.Evidence == nil
	case bridge.AdmissionGranted, bridge.AdmissionDenied:
		return verdict.Evidence != nil && verdict.Evidence.Validate() == nil
	default:
		return false
	}
}

func (authority *Authority) Drive(ctx context.Context, token bridge.Writer, ref bridge.RunRef, id bridge.Digest) (bridge.DriveReport, error) {
	if _, err := bridge.MarshalRequest(bridge.DriveRequest{Run: ref, FrozenID: id}); err != nil {
		return bridge.DriveReport{}, err
	}
	entry, err := authority.lockedWriter(ctx, ref, token)
	if err != nil {
		return bridge.DriveReport{}, err
	}
	defer entry.mu.Unlock()
	if old, exists := entry.control.state.cuts[string(id)]; exists {
		issued, err := entry.proof().verifiedCut(old)
		return issued.Drive, err
	}
	plan, nativeID, err := entry.proof().checkFrozen(id)
	if err != nil {
		return bridge.DriveReport{}, err
	}
	state := entry.native.State()
	report := driveReport(id, nativeID, state)
	effects, known := authority.dependencies(ctx, ref, plan.dependencies)
	report.Effects = effects
	if !known {
		report.State = bridge.DriveUnknown
		return report, heldUnknown(errors.New("required receiver commitment is not established"))
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	if report.State == bridge.DriveCompletedAttempt {
		return report, nil
	}
	if state.Started {
		return report, heldUnknown(errors.New("a prior attempt crossed the native write boundary"))
	}
	state, err = entry.native.Drive(nativeID)
	report = driveReport(id, nativeID, state)
	report.Effects = effects
	if err != nil || report.State != bridge.DriveCompletedAttempt {
		return report, heldUnknown(err)
	}
	return report, nil
}

func driveReport(id bridge.Digest, nativeID spec.Hash, state kernel.ManagedMomentState) bridge.DriveReport {
	report := bridge.DriveReport{
		FrozenID: id, Tail: anchor(state.Head), State: bridge.DriveNotStarted,
		Outcomes: []bridge.Anchor{}, Effects: []bridge.Effect{},
	}
	if state.Latest != nil && state.Latest.ID == nativeID {
		report.Outcomes = outcomeAnchors(state.Latest.Outcomes)
		if state.Latest.Final && string(state.Latest.Completeness) == bridge.Complete {
			report.State = bridge.DriveCompletedAttempt
			return report
		}
	}
	if state.Started {
		switch string(state.Completeness) {
		case bridge.Complete:
			report.State = bridge.DriveCompletedAttempt
		case bridge.Incomplete:
			report.State = bridge.DrivePartial
		default:
			report.State = bridge.DriveUnknown
		}
	}
	return report
}

func outcomeAnchors(outcomes []kernel.MomentOutcome) []bridge.Anchor {
	result := make([]bridge.Anchor, 0, len(outcomes))
	for _, outcome := range outcomes {
		if value := anchor(outcome.Anchor); value != nil {
			result = append(result, *value)
		}
	}
	return result
}

func (authority *Authority) dependencies(ctx context.Context, ref bridge.RunRef, required []EffectRequirement) ([]bridge.Effect, bool) {
	effects := make([]bridge.Effect, 0, len(required))
	known := true
	for _, requirement := range required {
		effect := bridge.Effect{ID: requirement.ID, Status: bridge.EffectUnknown}
		if authority.config.ObserveEffect != nil && ctx.Err() == nil {
			evidence, err := authority.config.ObserveEffect(ctx, ref, requirement)
			if err == nil && evidence.Effect.ID == requirement.ID && evidence.Committed &&
				evidence.ReceiverID == requirement.ReceiverID &&
				evidence.Effect.Status == bridge.EffectObserved && evidence.Effect.ReceiptDigest != nil &&
				evidence.Effect.ReceiptDigest.Validate() == nil {
				digest := *evidence.Effect.ReceiptDigest
				effect.Status = bridge.EffectObserved
				effect.ReceiptDigest = &digest
			}
		}
		if effect.Status != bridge.EffectObserved {
			known = false
		}
		effects = append(effects, effect)
	}
	return effects, known
}

func (authority *Authority) Settle(ctx context.Context, token bridge.Writer, ref bridge.RunRef, id bridge.Digest) (bridge.Cut, error) {
	if _, err := bridge.MarshalRequest(bridge.SettleRequest{Run: ref, FrozenID: id}); err != nil {
		return bridge.Cut{}, err
	}
	entry, err := authority.lockedWriter(ctx, ref, token)
	if err != nil {
		return bridge.Cut{}, err
	}
	defer entry.mu.Unlock()
	return authority.settle(ctx, entry, id)
}

func (authority *Authority) settle(ctx context.Context, entry *run, id bridge.Digest) (bridge.Cut, error) {
	if old, exists := entry.control.state.cuts[string(id)]; exists {
		issued, err := entry.proof().verifiedCut(old)
		return issued.Cut, err
	}
	plan, nativeID, err := entry.proof().checkFrozen(id)
	if err != nil {
		return bridge.Cut{}, err
	}
	state := entry.native.State()
	reply := bridge.Cut{
		Run: entry.ref, Moment: plan.expect.Moment, Anchor: anchor(state.Head), Completeness: bridge.Unknown,
		Effects: []bridge.Effect{},
	}
	effects, known := authority.dependencies(ctx, entry.ref, plan.dependencies)
	if !known {
		for _, effect := range effects {
			if effect.Status != bridge.EffectObserved {
				reply.Effects = append(reply.Effects, effect)
			}
		}
		return reply, heldUnknown(errors.New("required effect withheld publication"))
	}
	if err := ctx.Err(); err != nil {
		return reply, err
	}
	cut, err := entry.native.Settle(nativeID)
	if cut.ID != nativeID || cut.Moment != plan.moment {
		observed := entry.native.State()
		reply.Anchor = anchor(observed.Head)
		if observed.Open != nil && observed.Open.ID == nativeID && observed.Completeness == kernel.MomentIncomplete {
			reply.Completeness = bridge.Incomplete
		}
		return reply, heldUnknown(err)
	}
	reply.Final = cut.Final
	reply.Completeness = string(cut.Completeness)
	reply.Anchor = anchor(cut.Anchor)
	if err != nil || !reply.Final || reply.Completeness != bridge.Complete || reply.Anchor == nil {
		return reply, heldUnknown(err)
	}
	if head := anchor(entry.native.State().Head); head == nil || !reply.Anchor.Match(*head) {
		reply.Completeness = bridge.Unknown
		return reply, heldUnknown(errors.New("native settlement does not bind the current physical head"))
	}

	// Persist the native finality witness before disclosing the handle.
	handle := cutHandle(entry.ref, id, *reply.Anchor)
	reply.Handle = &handle
	drive := bridge.DriveReport{
		FrozenID: id, State: bridge.DriveCompletedAttempt, Tail: reply.Anchor,
		Outcomes: outcomeAnchors(cut.Outcomes), Effects: effects,
	}
	intents, err := settledIntents(plan, entry.control.state.frozen.Refused, cut.Outcomes)
	if err != nil {
		reply.Handle = nil
		reply.Completeness = bridge.Unknown
		return reply, heldUnknown(err)
	}
	data, err := json.Marshal(issuedCut{Cut: reply, Drive: drive, Intents: intents})
	if err == nil {
		err = entry.control.append(controlRecord{
			Kind: "settled", Cut: &storedCut{BridgeID: string(id), Data: data},
		})
	}
	if err != nil {
		reply.Handle = nil
		return reply, heldUnknown(err)
	}
	return reply, nil
}

func settledIntents(plan freezePlan, refusals []string, outcomes []kernel.MomentOutcome) ([]intentVerdict, error) {
	verdicts := make(map[string]intentVerdict, len(plan.prayers))
	for _, id := range refusals {
		verdicts[id] = intentVerdict{ID: id, Status: bridge.AdmissionRefused}
	}
	for _, outcome := range outcomes {
		id := string(outcome.IntentID)
		if _, repeated := verdicts[id]; repeated {
			return nil, errors.New("native verdict repeats a frozen intent")
		}
		verdicts[id] = intentVerdict{ID: id, Status: outcome.Status, Evidence: anchor(outcome.Anchor)}
	}
	result := make([]intentVerdict, 0, len(plan.prayers))
	for _, prayer := range plan.prayers {
		verdict, found := verdicts[string(prayer.IntentID)]
		if !found || !verdict.valid() {
			return nil, errors.New("native settlement lacks a verified verdict for an admitted intent")
		}
		result = append(result, verdict)
	}
	return result, nil
}

func cutHandle(ref bridge.RunRef, id bridge.Digest, anchor bridge.Anchor) bridge.CutHandle {
	return bridge.CutHandle(identity("origin.run.cut-handle/1\n", "cut-",
		ref.WorldID, ref.RunID, string(id), string(anchor.PrefixRoot), string(anchor.Position), string(anchor.PayloadDigest)))
}

func decodeCut(ref bridge.RunRef, stored storedCut) (issuedCut, error) {
	var issued issuedCut
	if err := json.Unmarshal(stored.Data, &issued); err != nil {
		return issued, errors.Join(errControlAmbiguous, err)
	}
	cut, drive := issued.Cut, issued.Drive
	if cut.Run != ref || !cut.Final || cut.Completeness != bridge.Complete || cut.Anchor == nil ||
		drive.Tail == nil || !cut.Anchor.Match(*drive.Tail) || string(drive.FrozenID) != stored.BridgeID ||
		cut.Handle == nil || *cut.Handle != cutHandle(ref, drive.FrozenID, *cut.Anchor) || drive.State != bridge.DriveCompletedAttempt {
		return issuedCut{}, errControlAmbiguous
	}
	return issued, nil
}

func (proof runProof) verifiedCut(stored storedCut) (issuedCut, error) {
	native, err := proof.native.VerifiedMomentCut(stored.nativeID)
	if err != nil {
		return issuedCut{}, heldUnknown(err)
	}
	issued, err := verifyCutProjection(proof.ref, stored, native)
	if err != nil {
		return issuedCut{}, heldUnknown(err)
	}
	if err := proof.verifyNativeAnchor(issued.Cut.Anchor); err != nil {
		return issuedCut{}, err
	}
	for i := range issued.Drive.Outcomes {
		if err := proof.verifyNativeAnchor(&issued.Drive.Outcomes[i]); err != nil {
			return issuedCut{}, err
		}
	}
	return issued, nil
}

func verifyCutProjection(ref bridge.RunRef, stored storedCut, native kernel.ManagedMomentCut) (issuedCut, error) {
	issued, err := decodeCut(ref, stored)
	if err != nil {
		return issuedCut{}, err
	}
	head := anchor(native.Anchor)
	if stored.nativeID == "" || native.ID != stored.nativeID || !native.Final ||
		native.Completeness != kernel.MomentComplete || uint64(native.Moment) != stored.moment ||
		issued.Cut.Moment != bridge.NewCounter(stored.moment) || head == nil || !issued.Cut.Anchor.Match(*head) ||
		len(issued.Drive.Outcomes) != len(native.Outcomes) || len(issued.Intents) != len(stored.admitted) {
		return issuedCut{}, errors.New("authority settlement does not match a retained native ACK")
	}
	admitted := make(map[string]bool, len(stored.admitted))
	refused := make(map[string]bool, len(stored.refused))
	outcomes := make(map[string]kernel.MomentOutcome, len(native.Outcomes))
	for _, id := range stored.admitted {
		admitted[id] = true
	}
	for _, id := range stored.refused {
		refused[id] = true
	}
	for i, result := range native.Outcomes {
		id := string(result.IntentID)
		bound := anchor(result.Anchor)
		if _, exists := outcomes[id]; exists || bound == nil || !issued.Drive.Outcomes[i].Match(*bound) {
			return issuedCut{}, errors.New("authority outcome anchor disagrees with native ACK")
		}
		outcomes[id] = result
	}
	for _, verdict := range issued.Intents {
		result, resolved := outcomes[verdict.ID]
		if !admitted[verdict.ID] || !verdict.valid() {
			return issuedCut{}, errors.New("authority cut does not account for each admitted intent once")
		}
		delete(admitted, verdict.ID)
		if refused[verdict.ID] {
			if resolved || verdict.Status != bridge.AdmissionRefused {
				return issuedCut{}, errors.New("authority refusal disagrees with native ACK")
			}
			continue
		}
		if !resolved || verdict.Status != result.Status || verdict.Evidence == nil ||
			!verdict.Evidence.Match(*anchor(result.Anchor)) {
			return issuedCut{}, errors.New("authority intent verdict disagrees with native ACK")
		}
	}
	return issued, nil
}

func (proof runProof) verifyNativeAnchor(bound *bridge.Anchor) error {
	if bound == nil || bound.Validate() != nil {
		return heldUnknown(errors.New("missing physical evidence anchor"))
	}
	position, _ := bound.Position.Uint64()
	if err := proof.native.VerifyAnchor(chronos.PrefixAnchor{
		PrefixRoot: spec.Hash(bound.PrefixRoot), Position: spec.LedgerPosition(position), PayloadDigest: spec.Hash(bound.PayloadDigest),
	}); err != nil {
		return heldUnknown(err)
	}
	return nil
}

func (authority *Authority) Recover(ctx context.Context, token bridge.Writer, request bridge.RecoveryRequest) (bridge.RecoveryReport, error) {
	if _, err := bridge.MarshalRequest(request); err != nil {
		return bridge.RecoveryReport{}, err
	}
	entry, err := authority.lockedWriter(ctx, request.Run, token)
	if err != nil {
		return bridge.RecoveryReport{}, err
	}
	defer entry.mu.Unlock()

	result, err := authority.inspectRecovery(ctx, entry)
	if err != nil {
		return result, err
	}
	if result.ObservedTail == nil || result.ObservedTail.PrefixRoot != request.ExpectedRoot {
		return result, &bridge.Refusal{Code: bridge.CodeStaleExpectedRoot}
	}
	if request.Mode == bridge.RecoverInspect || result.State == "safe" || result.State == "frozen" {
		return result, nil
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if result.State == "frozen-unbound" && result.Open != nil {
		// Native open reached disk before authority bound its bridge ID.
		// inspectRecovery independently reconstructed the exact open frame.
		plan, err := entry.proof().loadFreeze()
		if err != nil {
			return result, err
		}
		native := entry.native.State().Open
		if native == nil {
			return result, heldUnknown(errors.New("missing native open evidence on adoption"))
		}
		frozen, err := persistFrozen(entry, plan, *native)
		if err != nil || frozen.ID != result.Open.ID {
			return result, heldUnknown(err)
		}
		return authority.inspectRecovery(ctx, entry)
	}
	if result.State == "freeze-pending" {
		// Resume exactly the authority-owned selection from its durable
		// request. The caller cannot substitute a new expectation or inputs.
		plan, err := entry.proof().loadFreeze()
		if err != nil {
			return result, err
		}
		if _, err := executeFreeze(ctx, entry, plan); err != nil {
			var refusal *bridge.Refusal
			if !errors.As(err, &refusal) ||
				(!errors.Is(refusal.Cause, kernel.ErrManagedMomentEmpty) && !errors.Is(refusal.Cause, kernel.ErrManagedMomentCapacity)) {
				return result, err
			}
		}
		return authority.inspectRecovery(ctx, entry)
	}
	if result.State != "settle-ready" || result.Open == nil || len(result.Unresolved) != 0 {
		return result, heldUnknown(errors.New("verification has not established a safe adoption"))
	}
	_, err = authority.settle(ctx, entry, result.Open.ID)
	if err != nil {
		return result, err
	}
	return authority.inspectRecovery(ctx, entry)
}

func (authority *Authority) inspectRecovery(ctx context.Context, entry *run) (bridge.RecoveryReport, error) {
	native := entry.native.State()
	control := entry.control.state
	result := bridge.RecoveryReport{
		State: "safe", ObservedTail: anchor(native.Head), Unresolved: []bridge.Effect{},
	}
	for candidate := control.lastCut; candidate != nil; candidate = candidate.previous {
		issued, err := entry.proof().verifiedCut(*candidate)
		if err != nil {
			result.State = "held-unknown"
			continue
		}
		result.LastSafe = &issued.Cut
		break
	}
	if result.State == "held-unknown" {
		return result, nil
	}
	if control.freeze == nil {
		var latest *bridge.Anchor
		if native.Latest != nil {
			latest = anchor(native.Latest.Anchor)
		}
		if native.Open != nil || (native.Latest != nil &&
			(result.LastSafe == nil || latest == nil || !result.LastSafe.Anchor.Match(*latest))) {
			result.State = "held-unknown"
		}
		return result, nil
	}
	plan, err := entry.proof().loadFreeze()
	if err != nil {
		return result, err
	}
	var nativeID spec.Hash
	switch {
	case control.frozen != nil:
		frozen, err := decodeFrozen(entry.ref, plan, *control.frozen)
		if err != nil {
			return result, err
		}
		result.Open = &frozen
		verifiedPlan, id, err := entry.proof().checkFrozen(frozen.ID)
		if err != nil {
			result.State = "held-unknown"
			return result, nil
		}
		plan = verifiedPlan
		nativeID = id
	case native.Open != nil:
		frozen, err := buildFrozen(entry.ref, plan, *native.Open)
		if err != nil {
			result.State = "held-unknown"
			return result, nil
		}
		result.Open = &frozen
		if native.Started {
			result.State = "held-unknown"
		} else {
			result.State = "frozen-unbound"
		}
		return result, nil
	default:
		if err := verifyPendingPrior(entry, plan, native); err != nil {
			result.State = "held-unknown"
		} else {
			result.State = "freeze-pending"
		}
		return result, nil
	}
	effects, known := authority.dependencies(ctx, entry.ref, plan.dependencies)
	if !known {
		for _, effect := range effects {
			if effect.Status != bridge.EffectObserved {
				result.Unresolved = append(result.Unresolved, effect)
			}
		}
		result.State = "held-unknown"
		return result, nil
	}
	switch driveReport(result.Open.ID, nativeID, native).State {
	case bridge.DriveNotStarted:
		result.State = "frozen"
	case bridge.DriveCompletedAttempt:
		result.State = "settle-ready"
	case bridge.DrivePartial:
		result.State = "incomplete"
	default:
		result.State = "held-unknown"
	}
	return result, nil
}

func heldUnknown(cause error) error {
	return &bridge.Refusal{Code: bridge.CodeHeldUnknown, Cause: cause}
}
