package house

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
)

const waitRules = " You may omit next_wait from your submission and still be invited to take another task. To pause new invitations, pick one task from wait_candidates and set mode=wait and task=TASK_ID. You become eligible again when another resident submits or retracts that task, or it can no longer be assigned under this volume’s rules. Eligibility does not guarantee an invitation or mean that task passed review. With mode=wait_if_all, you also agree to accept one invitation if all residents who have not retired are waiting. With mode=retire and an empty task, you will not be invited again in this volume. You may retire even when no other tasks are listed. These choices take effect only when this submission is officially accepted."

type waitChoice struct {
	Mode string `json:"mode"`
	Task string `json:"task"`
}

const (
	waitForTask  = "wait"
	waitIfAll    = "wait_if_all"
	retireInBook = "retire"
)

func toolsWithWaiting() ([]tool, error) {
	out := slices.Clone(tools)
	for i, t := range out {
		if t.Name != handIn {
			continue
		}
		var schema, props map[string]json.RawMessage
		if err := json.Unmarshal(t.Schema, &schema); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(schema["properties"], &props); err != nil {
			return nil, err
		}
		props["next_wait"] = json.RawMessage(`{"type":"object","properties":{"mode":{"type":"string","enum":["wait","wait_if_all","retire"]},"task":{"type":"string"}},"required":["mode","task"],"additionalProperties":false}`)
		var err error
		schema["properties"], err = json.Marshal(props)
		if err != nil {
			return nil, err
		}
		out[i].Schema, err = json.Marshal(schema)
		out[i].Description += " Optional next_wait: decide only for yourself whether to wait for a task or retire after this submission."
		return out, err
	}
	return nil, errors.New("a volume that supports waiting by topic must provide hand_in")
}

func receiveWait(raw json.RawMessage, current string, picks []string) (waitChoice, error) {
	var input struct {
		Mode *string `json:"mode"`
		Task *string `json:"task"`
	}
	if decode(raw, &input) != nil || input.Mode == nil || input.Task == nil {
		return waitChoice{}, errors.New("next_wait only takes mode and task; omit it to neither wait nor retire")
	}
	w := waitChoice{Mode: *input.Mode, Task: *input.Task}
	switch w.Mode {
	case waitForTask, waitIfAll:
		if w.Task == "" || w.Task == current || !slices.Contains(picks, w.Task) {
			return waitChoice{}, errors.New("choose a different task from this packet’s wait_candidates")
		}
	case retireInBook:
		if w.Task != "" {
			return waitChoice{}, errors.New("leave task empty when retiring")
		}
	default:
		return waitChoice{}, errors.New("next_wait mode must be wait, wait_if_all, or retire")
	}
	return w, nil
}

type waitCandidate struct {
	Task  string `json:"task"`
	Words string `json:"question_text"`
}

func waitCandidates(tasks []task, picks []string, current string) []waitCandidate {
	var candidates []waitCandidate
	for _, id := range picks {
		if t, ok := findTask(tasks, id); ok && id != current {
			candidates = append(candidates, waitCandidate{id, TaskPreview(t.Question.Words)})
		}
	}
	return candidates
}

type waitFact struct {
	Line int    `json:"line"`
	Kind string `json:"event"`
}

// A return carries only the public event kind and its line, not the other
// author's identity, evidence, conclusion or free-form reason.
type waitNotice struct {
	From           int        `json:"submission_line"`
	Task           string     `json:"waited_for_task"`
	Trigger        *waitFact  `json:"eligibility_trigger,omitempty"`
	Facts          []waitFact `json:"facts_through_invitation,omitempty"`
	Omitted        int        `json:"earlier_facts_omitted,omitempty"`
	EarlierVerdict *waitFact  `json:"earlier_verdict,omitempty"`
	ForAll         bool       `json:"accepted_if_all_wait,omitempty"`
}

const (
	waitFacts  = 5
	waitPassed = "review passed"
	waitFailed = "review failed"
)

func (n *waitNotice) observe(fact waitFact) {
	if len(n.Facts) == waitFacts {
		first := n.Facts[0]
		if first.Kind == waitPassed || first.Kind == waitFailed {
			n.EarlierVerdict = &first
		}
		copy(n.Facts, n.Facts[1:])
		n.Facts = n.Facts[:waitFacts-1]
		n.Omitted++
	}
	n.Facts = append(n.Facts, fact)
}

type waitingResident struct {
	signed    event
	notice    waitNotice
	uncertain int
}

func (w waitingResident) ready() bool {
	return w.uncertain == 0 && w.signed.NextWait.Mode != retireInBook && w.notice.Trigger != nil
}

// Rebuild only from durable house rows. A staged submission (submit-intent) cannot
// suspend a resident; the matching accepted projection (submit) carries the choice.
func (h *host) residentWaits() map[string]waitingResident {
	waits := make(map[string]waitingResident)
	if !h.config.WaitByTopic {
		return waits
	}
	wakes := make(map[int]event)
	claims := make(map[int]event)
	badRequests := make(map[string]map[string]bool)
	for _, e := range h.log.rows {
		switch e.Kind {
		case "wake":
			wakes[e.Wake] = e
		case "packet-claim":
			wake := wakes[e.Wake]
			if wake.Who == e.Who && slices.Contains(wake.Picks, e.Task) {
				claims[e.Wake] = e
				if h.config.Present && wake.Return != nil {
					if w, ok := waits[e.Who]; ok && w.notice.From == wake.Return.From && wake.Family == e.Family {
						delete(waits, e.Who) // The local resident explicitly took the offered work.
					}
				}
			}
		case "submit", "retract":
			claim, ok := claims[e.Wake]
			if !ok || claim.Task != e.Task || claim.Who != e.Who {
				continue
			}
		case "settled", "unknown":
			invite := wakes[e.Wake]
			w, waiting := waits[e.Who]
			if waiting && invite.Return != nil && isInvitationReceipt(e, invite) && w.notice.From == invite.Return.From {
				if e.Kind == "settled" {
					delete(waits, e.Who)
				} else {
					// The charge may cover a delivered invitation. Preserve
					// the unresolved order, but never offer it under a new ID.
					w.uncertain = e.Line
					waits[e.Who] = w
				}
			}
		}
		fact, releases := waitChange(e, badRequests)
		if fact != "" {
			for who, waiting := range waits {
				// A local wake may have started earlier and completed later.
				// These waits are ordered by durable facts, not wake numbers.
				olderWake := h.config.PresentInstance == "" && e.Wake <= waiting.signed.Wake
				if waiting.signed.NextWait.Mode == retireInBook || waiting.notice.Task != e.Task ||
					((e.Kind == "submit" || e.Kind == "retract") && (olderWake || e.Who == who)) {
					continue
				}
				seen := &waitFact{e.Line, fact}
				if releases && waiting.notice.Trigger == nil {
					waiting.notice.Trigger = seen
				}
				waiting.notice.observe(*seen)
				waits[who] = waiting
			}
		}
		if e.Kind == "submit" && e.Reason == "" && e.Wake > 0 && e.NextWait != nil {
			if _, waiting := waits[e.Who]; !waiting {
				waits[e.Who] = waitingResident{signed: e, notice: waitNotice{From: e.Line, Task: e.NextWait.Task}}
			}
		}
	}
	return waits
}

func isInvitationReceipt(e, wake event) bool {
	return e.Who == wake.Who && e.Wake == wake.Wake &&
		(strings.HasPrefix(e.Request, fmt.Sprintf("wake%d/select/", wake.Wake)) ||
			strings.HasPrefix(e.Request, fmt.Sprintf("wake%d/work/", wake.Wake)))
}

var errUnconfirmedReturn = errors.New("delivery of the first invitation after waiting is unconfirmed")

func (h *host) unconfirmedReturn(wake event, err error) bool {
	return wake.Return != nil && errors.Is(err, seatbudget.ErrUncertain) &&
		!slices.ContainsFunc(h.log.rows, func(e event) bool { return e.Kind == "settled" && isInvitationReceipt(e, wake) })
}

func waitChange(e event, badRequests map[string]map[string]bool) (kind string, releases bool) {
	switch {
	case e.Kind == "submit" && e.Reason == "" && e.Wake > 0 && e.Entry != "":
		return "another resident submitted the task", true
	case e.Kind == "retract" && e.Wake > 0:
		return "another resident retracted the claim", true
	case e.Kind == "review" && e.Verdict == waitPassed:
		return waitPassed, true
	case e.Kind == "review" && e.Verdict == waitFailed:
		return waitFailed, false
	case e.Kind == "handoff-declined":
		return "this task cannot be handed off and will not be assigned again in this volume", true
	case e.Kind == "declined" && e.Task != "" && e.Entry == "" && !isBadRequest(e):
		return "this task was declined and will not be assigned again in this volume", true
	case e.Task != "" && e.Entry == "" && isBadRequest(e):
		if badRequests[e.Task] == nil {
			badRequests[e.Task] = make(map[string]bool)
		}
		requests := badRequests[e.Task]
		if len(requests) == 1 && !requests[e.Request] {
			requests[e.Request] = true
			return "the service declined this task twice; it will not be assigned again in this volume", true
		}
		requests[e.Request] = true
	}
	return "", false
}

// Rank only residents who can be asked. An independent review wake bypasses
// this selection: it completes an old obligation, not an invitation to a resident.
func (h *host) offerWake(wake event) event {
	if !h.config.WaitByTopic || len(wake.Picks) == 0 {
		return wake
	}
	waits := h.residentWaits()
	wake.Who = h.nextResident(wake.Wake, func(who string) bool {
		w, waiting := waits[who]
		return !waiting || w.ready()
	})
	if wake.Who == "" {
		wake.Who = h.nextResident(wake.Wake, func(who string) bool {
			w, waiting := waits[who]
			return waiting && w.uncertain == 0 && w.signed.NextWait.Mode == waitIfAll
		})
		if wake.Who == "" {
			wake.Picks = nil
			return wake
		}
	}
	if w, ok := waits[wake.Who]; ok {
		notice := w.notice
		notice.ForAll = !w.ready()
		wake.Return = &notice
	}
	return wake
}

func (h *host) waitsBlock() bool {
	waits := h.residentWaits()
	if !h.config.WaitByTopic || len(waits) != h.config.Residents {
		return false
	}
	for _, w := range waits {
		if w.ready() || w.uncertain == 0 && w.signed.NextWait.Mode == waitIfAll {
			return false
		}
	}
	return true
}

func residentWaitList(waits map[string]waitingResident) []waitingResident {
	list := make([]waitingResident, 0, len(waits))
	for _, w := range waits {
		list = append(list, w)
	}
	slices.SortFunc(list, func(a, b waitingResident) int { return strings.Compare(a.signed.Who, b.signed.Who) })
	return list
}

func (h *host) reportWaiting() {
	waits := residentWaitList(h.residentWaits())
	for _, w := range waits {
		if w.signed.NextWait.Mode == retireInBook {
			fmt.Fprintf(h.output, "%s: voluntarily retired (line %d)\n", w.signed.Who, w.signed.Line)
			continue
		}
		fmt.Fprintf(h.output, "%s: waiting for a submission or retraction on task %s (line %d)", w.signed.Who, w.notice.Task, w.signed.Line)
		if w.uncertain != 0 {
			fmt.Fprintf(h.output, "; invitation delivery at line %d is unconfirmed; no second invitation will be sent", w.uncertain)
		} else if w.ready() {
			fmt.Fprintf(h.output, "; line %d (%s), receipt of a new invitation is not yet confirmed", w.notice.Trigger.Line, w.notice.Trigger.Kind)
		} else if w.signed.NextWait.Mode == waitIfAll {
			fmt.Fprint(h.output, "; willing to take one invitation if everyone is waiting")
		}
		fmt.Fprintln(h.output)
	}
	if h.waitsBlock() && !h.finished() {
		if slices.ContainsFunc(waits, func(w waitingResident) bool { return w.uncertain != 0 }) {
			fmt.Fprintln(h.output, "Incomplete: no resident can be invited. Do not resend an invitation whose delivery is unconfirmed. Existing submissions can still be reviewed.")
		} else {
			fmt.Fprintln(h.output, "Incomplete: all residents are waiting or retired, and no one opted to accept the next invitation if everyone waits. Existing submissions can still be reviewed. The host cannot revoke a resident’s choice on their behalf, and reopening the volume will not clear it.")
		}
	}
}
