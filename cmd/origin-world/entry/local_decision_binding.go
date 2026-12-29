package entry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const localDecisionBindingPrefix = "decision-bind/v1:"

type localDecisionBinding struct {
	handoffRead       *localDecisionHandoffRead
	replyReceipt      *localHandoffReceipt
	publish           func(public []byte, mark string) error
	want              string
	selected          *worldProgram // the installed program preselected by the host
	live              *localDecisionLiveCut
	branchPreparation *branchDecisionPlan // Internal branch admission before the offer claim.
}

// A live turn pins the host's own verified cut, not an externally supplied
// deferred mark. Its reader and native writer remain independent.
type localDecisionLiveCut struct {
	physical string
	digest   string
	reader   *timeline.Session
	writer   *timeline.Session
}

// DeferLocalDecision gives the trusted local caller one public question and a
// separate book binding, without reading a reply or taking writer ownership.
func (e Engine) DeferLocalDecision(ctx context.Context, world, history string, at int, publish func([]byte, string) error) error {
	return e.deferLocalDecision(ctx, world, history, at, publish, nil)
}

func (e Engine) deferLocalDecision(ctx context.Context, world, history string, at int, publish func([]byte, string) error, selected *worldProgram) error {
	if publish == nil {
		return bad("Deferred-response prefetch requires a local caller to receive the prompt and token")
	}
	return e.decideLocal(ctx, world, history, &at, nil, nil, nil, &localDecisionBinding{publish: publish, selected: selected})
}

// ResumeLocalDecision admits a reply only for the unchanged, previously
// offered question. An already recorded step never calls readReply.
func (e Engine) ResumeLocalDecision(ctx context.Context, world, history string, at int, mark string, readReply func() ([]byte, error)) error {
	if readReply == nil {
		return bad("Invalid local decision token")
	}
	return e.resumeLocalDecision(ctx, world, history, at, mark, func([]byte) ([]byte, error) {
		return readReply()
	}, nil)
}

func (e Engine) resumeLocalDecision(ctx context.Context, world, history string, at int, mark string, exchange func([]byte) ([]byte, error), selected *worldProgram) error {
	return e.resumeLocalDecisionObserved(ctx, world, history, at, mark, exchange, selected, nil)
}

func (e Engine) resumeLocalDecisionObserved(ctx context.Context, world, history string, at int, mark string, exchange func([]byte) ([]byte, error), selected *worldProgram, receipt *localHandoffReceipt) error {
	hexDigest, ok := strings.CutPrefix(mark, localDecisionBindingPrefix)
	if !ok || len(hexDigest) != sha256.Size*2 || hexDigest != strings.ToLower(hexDigest) {
		return bad("Invalid local decision token")
	}
	if _, err := hex.DecodeString(hexDigest); err != nil {
		return bad("Invalid local decision token")
	}
	binding := &localDecisionBinding{want: mark, selected: selected, replyReceipt: receipt}
	if receipt == nil {
		return e.decideLocal(ctx, world, history, &at, exchange, nil, nil, binding)
	}
	return e.decideLocalWithOutcome(ctx, world, history, &at, exchange, nil, nil, binding, &receipt.outcome, nil)
}

// Only a seat on the selected installed law can bind a deferred reply.
func (e Engine) localDecisionBindingSeat(seat pack.LocalDecisionSeat) string {
	if e.LocalTaskRuleID != "" || e.LocalWinterRuleID != "" ||
		seat.Question == nil || strings.ContainsRune(seat.Binding, 0) {
		return ""
	}
	return seat.Binding
}

// The digest is a consistency check retained by the caller, not a credential.
// Locators, the physical ID and the public wire bytes stay out of the mark.
func localDecisionMark(root, world, history, physicalID, seat string, at int, prefix string, public []byte) string {
	// The fields before public cannot contain a NUL; the public bytes are
	// the final field and include the same LF framing as stdout.
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%d\x00%s\x00",
		localDecisionBindingPrefix, root, world, history, physicalID, seat, at, prefix)
	h.Write(public)
	h.Write([]byte{'\n'})
	return localDecisionBindingPrefix + hex.EncodeToString(h.Sum(nil))
}
