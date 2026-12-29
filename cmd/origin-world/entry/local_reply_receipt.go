package entry

import (
	"bytes"
	"context"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

type localHandoffReceipt struct {
	drop, dropID string
	step         int
	outcome      LocalDecisionOutcome
	frozen       *localFrozenReply
	seen         timeline.History
	sameBook     func(timeline.History) bool
	status       string
}

type localFrozenReply struct {
	question, answer []byte
	request          localReplyRequest
}

func (receipt *localHandoffReceipt) request() (localReplyRequest, bool) {
	var request localReplyRequest
	raw, err := readLocalHandoffFile(receipt.drop, localReplyRequestFile, localReplyMetaLimit)
	ok := err == nil && replyMeta(raw, &request) && request.Kind == localReplyRequestKind &&
		replyDigestValid(request.Ref) && replyDigestValid(request.Generation) && validReplyAttempt(request.Attempt)
	return request, ok
}

func (receipt *localHandoffReceipt) capture(question, raw []byte, generation string, request localReplyRequest) bool {
	latest, ok := receipt.request()
	observed := makeReplyStub(receipt.dropID, question, raw, generation, request.Attempt)
	if !ok || latest != request || request != observed.request() {
		return false
	}
	reply := raw
	if bytes.HasSuffix(reply, []byte{'\n'}) {
		reply = bytes.TrimSuffix(reply[:len(reply)-1], []byte{'\r'})
	}
	receipt.frozen = &localFrozenReply{question: bytes.Clone(question), answer: bytes.Clone(reply), request: request}
	return true
}

// prior observes a verified old event, never a new commit. Only the explicit
// receipt mode can ask to inspect an old reply; refusal of its original
// generation happens before any answer bytes are read. After a live exchange
// never re-open the file to describe that invocation.
func (receipt *localHandoffReceipt) prior(ctx context.Context, public []byte, question localQuestion,
	seat pack.LocalDecisionSeat, h timeline.History, inspect bool) {
	if receipt.frozen == nil && inspect {
		_, err := readLocalHandoffAnswer(ctx, receipt.drop, receipt.dropID, public, receipt)
		if err != nil {
			receipt.frozen = nil
			return
		}
	}
	if receipt.frozen == nil {
		return
	}
	steps, ok := nativeStepRange(h, receipt.step-1, receipt.step)
	if !ok || len(steps) != 1 {
		return
	}
	receipt.seen, receipt.status = h, replyExpired
	if seat.ReplyEvidence == nil {
		return
	}
	old := seat.ReplyEvidence(receipt.step, steps[0].Payload)
	reply := receipt.frozen.answer
	if old.Action == "" || object(reply) != nil {
		return
	}
	proposed, err := question.input(reply)
	if err != nil {
		return
	}
	got := seat.ReplyEvidence(receipt.step, proposed)
	switch {
	case got.Action == "":
		return
	case got.Action != old.Action:
		receipt.status = replyMismatch
	case got.ReplyDigest != "" && old.ReplyDigest != "" && got.ReplyDigest != old.ReplyDigest:
		receipt.status = replyMismatch
	case got.ReplyDigest != "" && got.ReplyDigest == old.ReplyDigest:
		receipt.status = replyOldReplyMatch
	default:
		receipt.status = replyOldAction
	}
}

func (receipt *localHandoffReceipt) publish(ctx context.Context) {
	if receipt.frozen == nil || ctx.Err() != nil {
		return
	}
	status := receipt.status
	confirmed := receipt.outcome.Confirmed && receipt.outcome.Step == receipt.step
	if confirmed {
		status = replyRecorded
	} else if receipt.outcome.Step != 0 {
		return // Admitted but unconfirmed: do not occupy the terminal slot.
	}
	if !isTerminalReplyStatus(status) {
		return
	}
	request, ok := receipt.request()
	if !ok || request != receipt.frozen.request ||
		!sameReplyQuestion(receipt.drop, receipt.dropID, receipt.frozen.question) {
		return
	}
	dir, err := openLocalReplyDirectory(receipt.drop, receipt.dropID)
	if err != nil {
		return
	}
	defer dir.release()
	if !receipt.canPublish(ctx, request) {
		return
	}
	// Never reread a convenient current decision.json here: the receipt
	// is for the exact exchange snapshot the native writer actually used.
	result := localReplyResult(status, request.Ref, receipt.step)
	if err := dir.publish(localReplyResultFile, packReplyMeta(result)); err != nil && confirmed {
		receipt.publishObserved(ctx, dir, request, result)
	}
}

func (receipt *localHandoffReceipt) canPublish(ctx context.Context, request localReplyRequest) bool {
	latest, ok := receipt.request()
	return ok && latest == request && ctx.Err() == nil &&
		receipt.sameBook != nil && receipt.sameBook(receipt.seen) &&
		sameReplyQuestion(receipt.drop, receipt.dropID, receipt.frozen.question) && ctx.Err() == nil
}

func (receipt *localHandoffReceipt) publishObserved(ctx context.Context, dir localReplyDirectory,
	request localReplyRequest, result LocalReplyResult) {
	primary, err := readLocalReplyProof(receipt.drop, localReplyResultFile)
	old, ok := parseLocalReplyResult(primary.raw, result.Ref)
	if err != nil || !ok || old.Step != result.Step || !isPriorReplyMatch(old.Status) {
		return
	}
	proof, err := readLocalReplyProof(receipt.drop, localReplyRequestFile)
	if err != nil || !bytes.Equal(proof.raw, packReplyMeta(request)) {
		return
	}
	temp, _, err := dir.stage(packReplyMeta(result))
	if err != nil {
		return
	}
	defer dir.remove(temp)
	if receipt.canPublish(ctx, request) && primary.stillAt(receipt.drop, localReplyResultFile) &&
		proof.stillAt(receipt.drop, localReplyRequestFile) &&
		sameReplyQuestion(receipt.drop, receipt.dropID, receipt.frozen.question) && ctx.Err() == nil {
		_ = dir.rename(temp, localReplyRecordedFile)
	}
}
