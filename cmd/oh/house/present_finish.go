package house

import (
	"context"
	"encoding/json"
	"errors"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/worldpack/oh"
)

const presentReturn = "retract-intent"

func (h *host) presentPlan(wake int) (event, bool) {
	if plan, ok := h.presentEvent(wake, "submit-intent"); ok {
		return plan, true
	}
	return h.presentEvent(wake, presentReturn)
}

func (h *host) closePresent(wake event) error {
	if _, closed := h.presentEvent(wake.Wake, "wake-closed"); closed {
		return nil
	}
	return h.log.add(event{Kind: "wake-closed", Wake: wake.Wake, Who: wake.Who})
}

// actPresent does not allocate a wake. It either executes the action on the
// active claim or returns the receipt of that exact historical action.
func (h *host) actPresent(ctx context.Context, claim event, raw json.RawMessage, reason string) error {
	wake, ok := h.presentEvent(claim.Wake, "wake")
	if !ok || wake.Task != claim.Task || wake.Who != claim.Who || wake.Family != claim.Family {
		return errors.New("the original wake and task choice for this claim are missing")
	}
	if _, err := rebuildClaimPacket(ctx, h.lib, h.config, h.source, claim, h.log.rows); err != nil {
		return err
	}
	t, _ := findTask(h.config.Tasks, claim.Task)
	var answer work
	intent := event{Kind: presentReturn, Wake: claim.Wake, Task: claim.Task, Who: claim.Who, Reason: reason}
	if reason == "" {
		var err error
		answer, err = h.receiveFromWake(wake, t, raw)
		if err != nil {
			return err
		}
		encoded, err := json.Marshal(answer)
		if err != nil {
			return err
		}
		intent.Kind, intent.Ref, intent.NextWait = "submit-intent", bridge.DigestBytes(encoded), answer.NextWait
	}
	plan, planned := h.presentPlan(wake.Wake)
	if planned {
		if plan.Kind != intent.Kind || plan.Ref != intent.Ref || plan.Reason != intent.Reason ||
			!sameNextWait(plan.NextWait, intent.NextWait) {
			return errors.New("this wake already has a different action or submission; the original action was not replaced")
		}
	} else {
		if _, closed := h.presentEvent(wake.Wake, "wake-closed"); closed {
			return errors.New("this wake is not currently open for action")
		}
		plan = intent
		var entry oh.Entry
		if plan.Kind == "submit-intent" {
			prepared, staged, err := h.prepareHandIn(ctx, t, claim, answer)
			if err != nil {
				return err
			}
			entry, plan = prepared, staged
		}
		if err := h.log.add(plan); err != nil {
			return err
		}
		if entry.Submission != nil {
			if err := h.append(entry); err != nil {
				return err
			}
		}
	}
	done, err := h.finishPresent(ctx, wake, claim, t, plan)
	if err != nil {
		return err
	}
	return json.NewEncoder(h.output).Encode(done)
}

func sameNextWait(a, b *waitChoice) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// Recover only an already explicit, durable action, never a preview or an
// unsubmitted answer. Every later in-person dispatch and independent review
// runs this under the same host lock before it can allocate another ledger step.
func (h *host) recoverPresent(ctx context.Context) error {
	for _, wake := range h.openPresentWakes() {
		plan, found := h.presentPlan(wake.Wake)
		if !found {
			if _, declined := h.presentEvent(wake.Wake, "handoff-declined"); declined {
				if err := h.closePresent(wake); err != nil {
					return err
				}
			}
			continue
		}
		claim, ok := h.presentEvent(wake.Wake, "packet-claim")
		t, known := findTask(h.config.Tasks, claim.Task)
		if !ok || !known || wake.Task != claim.Task || wake.Who != claim.Who || wake.Family != claim.Family ||
			plan.Task != claim.Task || plan.Who != claim.Who {
			return errors.New("the offline action does not match the original wake and claim")
		}
		if _, err := rebuildClaimPacket(ctx, h.lib, h.config, h.source, claim, h.log.rows); err != nil {
			return err
		}
		if _, err := h.finishPresent(ctx, wake, claim, t, plan); err != nil {
			return err
		}
	}
	return nil
}

func (h *host) finishPresent(ctx context.Context, wake, claim event, t task, plan event) (event, error) {
	var done event
	var accepted bool
	switch plan.Kind {
	case "submit-intent":
		done, accepted = h.presentEvent(wake.Wake, "submit")
		if !accepted {
			if plan.Request != ledgerStep(len(h.view.Log)+1) {
				return event{}, errors.New("the staged offline submission does not match the original acceptance ledger step; nothing was resubmitted")
			}
			var answer work
			if err := h.lib.get(ctx, plan.Ref, &answer); err != nil {
				return event{}, err
			}
			sub, err := h.makeSubmission(ctx, t, claim, answer, plan.Ref)
			if err != nil {
				return event{}, err
			}
			entry := oh.Entry{Task: t.ID, Submission: &sub}
			if oh.Digest(entry) != plan.Entry {
				return event{}, errors.New("the staged offline submission does not match the original deliverable; nothing was resubmitted")
			}
			if err := h.append(entry); err != nil {
				return event{}, err
			}
			done, accepted = h.presentEvent(wake.Wake, "submit")
		}
		if accepted && (done.Reason != "" || done.Ref != plan.Ref || done.Entry != plan.Entry || done.Request != plan.Request) {
			return event{}, errors.New("no official receipt matches the original staged offline submission")
		}
	case presentReturn:
		done, accepted = h.presentEvent(wake.Wake, "retract")
		if !accepted {
			row := h.rows()[t.ID]
			if row.Submission == nil && row.Status != oh.Blocked {
				waste := oh.Waste{By: oh.Actor{Name: claim.Who, Family: claim.Family}, Reason: plan.Reason}
				if err := h.append(oh.Entry{Task: t.ID, Waste: &waste}); err != nil {
					return event{}, err
				}
			}
			done = event{Kind: "retract", Task: t.ID, Who: claim.Who, Wake: wake.Wake, Reason: plan.Reason}
			if err := h.log.add(done); err != nil {
				return event{}, err
			}
			done, accepted = h.presentEvent(wake.Wake, "retract")
		}
	}
	if !accepted {
		return event{}, errors.New("the offline action does not yet have an official receipt")
	}
	return done, h.closePresent(wake)
}
