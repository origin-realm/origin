package entry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const localQuestionLimit = 16 << 10

// LocalReplyLimit is the maximum UTF-8 reply size, excluding the line ending.
const LocalReplyLimit = 4 << 10

var (
	noLocalDecision = pack.ErrNoLocalDecision
	staleLocalHead  = errors.New("The original history or ledger head has changed; reread it and do not resubmit the old response")
)

// DecideLocal gives one restricted question to a trusted local exchange.
// The exchange sees neither the original history locator nor the write request.
// This is not an Engine.Do action and is not exposed through HTTP or author.
func (e Engine) DecideLocal(ctx context.Context, world, history string, at *int, exchange func([]byte) ([]byte, error)) error {
	return e.decideLocal(ctx, world, history, at, exchange, nil, nil, nil)
}

// LocalDecisionOutcome describes only this invocation. Step is zero until
// the native writer admits the answer, and Confirmed requires exact readback.
type LocalDecisionOutcome struct {
	Step      int
	Confirmed bool
}

// DecideLocalWithOutcome is the same exchange with host-only write status.
// An error in the command's final cleanup does not undo confirmed readback.
func (e Engine) DecideLocalWithOutcome(ctx context.Context, world, history string, at *int, exchange func([]byte) ([]byte, error)) (LocalDecisionOutcome, error) {
	var outcome LocalDecisionOutcome
	err := e.decideLocalWithOutcome(ctx, world, history, at, exchange, nil, nil, nil, &outcome, nil)
	return outcome, err
}

func (e Engine) decideLocal(ctx context.Context, world, history string, at *int, exchange func([]byte) ([]byte, error), task *LocalTaskDecision, receipt *LocalActionReceipt, binding *localDecisionBinding) error {
	return e.decideLocalWithOutcome(ctx, world, history, at, exchange, task, receipt, binding, nil, nil)
}

func (e Engine) decideLocalWithOutcome(ctx context.Context, world, history string, at *int, exchange func([]byte) ([]byte, error), task *LocalTaskDecision, receipt *LocalActionReceipt, binding *localDecisionBinding, outcome *LocalDecisionOutcome, handoffExchange localHandoffExchange) error {
	if e.Root == "" || !valid(history) || exchange == nil && task == nil && binding == nil && handoffExchange == nil {
		return bad("Local decision requires a ledger directory and a valid history ID")
	}
	var err error
	e.Root, err = filepath.Abs(e.Root)
	if err != nil {
		return err
	}
	var program worldProgram
	if binding != nil && binding.selected != nil {
		program = *binding.selected
	} else {
		program, err = e.selectProgram(world)
		if err != nil {
			return err
		}
	}
	w, seat := program.world, program.seat
	if at != nil && (*at < 0 || *at > w.Steps) {
		return bad("The expected ledger head for this local decision exceeds this world's step count")
	}
	if seat.Question == nil && task == nil {
		return bad("This world has no local decision seat")
	}
	var bindingSeat string
	var live *localDecisionLiveCut
	if binding != nil {
		live = binding.live
		bindingSeat = e.localDecisionBindingSeat(seat)
		if bindingSeat == "" {
			return bad("The current original decision seat does not support deferred responses")
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dir := filepath.Join(e.Root, world, history)
	if err := cleanPath(e.Root, world, history); err != nil {
		if at != nil {
			return localUnconfirmedDecision(*at + 1)
		}
		return err
	}
	if binding == nil || live != nil || binding.publish != nil || binding.handoffRead != nil {
		if err := localDecisionSeatReady(dir, at); err != nil {
			return err
		}
	}
	original, physical, err := captureLocalBook(dir, binding != nil)
	if err != nil {
		if at != nil {
			return localUnconfirmedDecision(*at + 1)
		}
		return err
	}
	var handoffRead *localDecisionHandoffRead
	if binding != nil {
		handoffRead = binding.handoffRead
	}
	var reader *timeline.Session
	var finishReplayQuestion func() seatQuestion
	switch {
	case live != nil:
		reader = live.reader
	case handoffRead != nil && handoffRead.reader != nil:
		reader = handoffRead.reader
	case task == nil && binding == nil && at != nil && *at > 0 && program.replayQuestion != nil:
		reader, finishReplayQuestion = program.localQuestionReader(*at)
	case handoffRead != nil || program.law.ReplayFactory() != nil:
		reader = program.newReader()
	default:
		reader = e.session(w)
	}
	if handoffRead == nil {
		e = e.withSession(w.ID, reader)
	}
	readBook := func() (timeline.History, string, error) {
		if binding != nil {
			// The head and the native root at the offered step must come
			// from the same verified cut, even after the book advances.
			return reader.VerifyPrefix(dir, *at)
		}
		h, err := e.history(dir, w)
		return h, "", err
	}
	h, prefix, err := readBook()
	var replayQuestion seatQuestion
	if finishReplayQuestion != nil {
		replayQuestion = finishReplayQuestion()
	}
	if err != nil {
		if at != nil {
			return localUnconfirmedDecision(*at + 1)
		}
		return err
	}
	head := len(h.States) - 1
	if task != nil && (head != *at || task.Digest != "" && h.Digest != task.Digest) {
		return staleLocalHead
	}
	if binding == nil && at != nil && head != *at {
		target := *at + 1
		if err := localSameBook(dir, original); err != nil {
			return localUnconfirmedDecision(target)
		}
		return localPriorDecision(seat, h, target)
	}
	questionAt := head
	if binding != nil {
		questionAt = *at
		if live != nil && (head != questionAt || prefix != live.digest || physical != live.physical) {
			return staleLocalHead
		}
		if binding.publish != nil && head != questionAt {
			return staleLocalHead
		}
		if handoffRead != nil && head != handoffRead.head {
			return staleLocalHead
		}
	}
	if questionAt >= w.Steps {
		return noLocalDecision
	}
	if task == nil {
		if err := allowBranchDecision(dir, questionAt, binding); err != nil {
			return err
		}
	}
	next := questionAt + 1
	previous := h.States[questionAt]
	var question localQuestion
	var taskOffer ResidentSuggestionQuestion
	if task == nil {
		ask := seat.Question
		if replayQuestion != nil && reader.BindVerifiedRead(dir, h.Digest) != nil {
			ask = replayQuestion
		}
		choice, offerErr := ask(next, previous)
		question, err = localQuestion{choice.Question, choice.Record}, offerErr
	} else {
		question, taskOffer, err = taskLocalQuestion(w, previous, history, head, h.Digest)
	}
	if err != nil {
		return err
	}
	public, err := json.Marshal(question.public)
	if err != nil {
		return err
	}
	if len(public) > localQuestionLimit {
		return errors.New("local decision question exceeds the size limit")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := localSameBook(dir, original); err != nil {
		return localUnconfirmedDecision(next)
	}
	if binding != nil && live == nil {
		mark := localDecisionMark(e.Root, world, history, physical, bindingSeat, questionAt, prefix, public)
		if binding.publish != nil {
			return binding.publish(public, mark)
		}
		if handoffRead != nil {
			// Pin the program and its verifier together for the rest of this
			// command. Later calls still check the live book and its bytes.
			if binding.selected == nil {
				binding.selected, handoffRead.reader = &program, reader
			}
			handoffRead.cut = localDecisionHandoffCut{
				public: public, mark: mark, seat: bindingSeat, physical: physical, digest: h.Digest,
			}
			return nil
		}
		if mark != binding.want {
			return staleLocalHead
		}
		if binding.replyReceipt != nil {
			binding.replyReceipt.sameBook = func(seen timeline.History) bool {
				if len(seen.States) == 0 || localSameBook(dir, original) != nil {
					return false
				}
				latest, currentPrefix, err := readBook()
				return err == nil && currentPrefix == prefix && localContainsPrefix(seen, latest) &&
					localSameBook(dir, original) == nil
			}
		}
		if head > questionAt {
			if binding.replyReceipt != nil {
				binding.replyReceipt.prior(ctx, public, question, seat, h, true)
			}
			return localPriorDecision(seat, h, next)
		}
	}
	if binding != nil {
		if err := localDecisionSeatReady(dir, at); err != nil {
			return err
		}
	}
	var reply, input []byte
	var adoption LocalTaskAdoption
	switch {
	case task != nil && task.Direct != nil:
		input, err = task.Direct.NativeInput(taskOffer.Actions)
	case task != nil && task.Offer != nil:
		return sendTaskOffer(taskOffer, task.Offer)
	case task != nil && task.Adopt != nil:
		adoption, err = task.Adopt(taskOffer)
		if err != nil {
			return err
		}
		suggestion := adoption.Suggestion
		if suggestion.World != taskOffer.World || suggestion.History != taskOffer.History ||
			suggestion.At != taskOffer.At || suggestion.Digest != taskOffer.Digest || suggestion.Law != taskOffer.Law {
			return staleLocalHead
		}
		reply, err = json.Marshal(taskAction{Action: suggestion.Action})
	case handoffExchange != nil:
		offer := localFactOffer(ctx, public, question.public, seat, w.Steps, w.ID, h, reader, dir, original)
		if offer.InspectHandoff != nil {
			record := question.input
			question.input = func(reply []byte) ([]byte, error) {
				return localFactInput(offer, seat.Handoff, dir, original, w.ID, h.Digest, record, reply)
			}
		}
		reply, err = handoffExchange(offer)
	default:
		reply, err = exchange(public)
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	markReplyRejected := func() {
		if binding != nil && binding.replyReceipt != nil {
			binding.replyReceipt.seen, binding.replyReceipt.status = h, replyRejected
		}
	}
	if input == nil {
		if len(reply) > LocalReplyLimit || !utf8.Valid(reply) {
			markReplyRejected()
			return bad("Local decision response must be a size-limited UTF-8 JSON object")
		}
		if err := object(reply); err != nil {
			markReplyRejected()
			return err
		}
		input, err = question.input(reply)
		if err != nil {
			if invalid, ok := err.(pack.InvalidLocalReply); ok {
				markReplyRejected()
				return bad(invalid.Error())
			}
			return err
		}
	}
	var source *RecordedResidentSource
	if adoption.Source != nil {
		source = &RecordedResidentSource{residentActionVersion, *adoption.Source}
	}
	if data := adoption.data; data != nil {
		sealed := RecordedResidentSource{residentDataActionVersion, data.source}
		_, bindErr := recordedResidentOffer(sealed, taskOffer)
		if source == nil || source.ResidentSuggestionReference != data.source || bindErr != nil {
			return noResidentSuggestionOffer
		}
		input, source = data.input, &sealed
	}
	recorded := input
	if source != nil {
		envelope, err := canonicalRecordedResidentAction(input, *source)
		if adoption.data != nil && (err != nil || envelope.action != adoption.Suggestion.Action) {
			return noResidentSuggestionOffer
		}
		if err != nil {
			return err
		}
		recorded, err = envelope.encode()
		if err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := localSameBook(dir, original); err != nil {
		return localUnconfirmedDecision(next)
	}

	prior := func(current timeline.History, currentPrefix string) error {
		if currentPrefix != prefix || !localContainsPrefix(h, current) || localSameBook(dir, original) != nil {
			return localUnconfirmedDecision(next)
		}
		if binding != nil && binding.replyReceipt != nil {
			binding.replyReceipt.prior(ctx, public, question, seat, current, false)
		}
		return localPriorDecision(seat, current, next)
	}

	// Do not hold writer ownership while waiting for an answer. Competing
	// ordinary actions can run; any such advance makes this one stale.
	return owned(dir, "run", func(ticket string) error {
		if err := localDecisionSeatReady(dir, &questionAt); err != nil {
			return err
		}
		if err := localSameBook(dir, original); err != nil {
			return localUnconfirmedDecision(next)
		}
		current, currentPrefix, err := readBook()
		if err != nil {
			return localUnconfirmedDecision(next)
		}
		if current.Digest != h.Digest || len(current.States) != len(h.States) {
			return prior(current, currentPrefix)
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		// Engine.run calls AllowsInput at the actual native write boundary.
		// Add a prior-state guard without changing Advance or replay behavior.
		guarded := w
		admitted := false
		markAdmitted := func() {
			admitted = true
			if outcome != nil {
				outcome.Step = next
			}
		}
		guarded.Accepts = func(step int, raw, input []byte) error {
			if step != next || !bytes.Equal(raw, previous) {
				return staleLocalHead
			}
			if err := localSameBook(dir, original); err != nil {
				return err
			}
			if err := w.AllowsInput(step, raw, input); err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if task == nil && seat.NativeRecord {
				admitted = true // The native prepare still has a pre-write veto.
			} else {
				markAdmitted()
			}
			return nil
		}
		position := 0
		request := Request{To: &next, Input: input}
		var native nativeRunInput
		writerEngine := e
		switch {
		case task == nil && seat.NativeRecord:
			if program.law.WriterFactory() != nil {
				// Open this writer under native ownership, using only its own
				// law instance and verified prefix, never the offer reader.
				var writer *timeline.Session
				if live != nil {
					writer = live.writer
				}
				if writer == nil {
					writer = program.newWriter()
				}
				writerEngine = e.withSession(w.ID, writer)
			}
			// The ordinary control request stays empty. Only this local
			// host can encode the native answer, after the exact root check.
			request.Input = []byte("{}")
			native.expectedRoot = h.Digest
			native.prepare = func(_ []byte) ([]byte, error) {
				if err := localSameBook(dir, original); err != nil {
					return nil, localUnconfirmedDecision(next)
				}
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				markAdmitted()
				return recorded, nil
			}
		case source != nil:
			native.prepare = func(admitted []byte) ([]byte, error) {
				if !bytes.Equal(admitted, input) {
					return nil, bad("admitted task input differs from the reviewed input")
				}
				return recorded, nil
			}
		}
		if task != nil || binding != nil {
			native.expectedRoot = h.Digest
		}
		err = writerEngine.run(ctx, dir, ticket, guarded, request, func(row Row) error {
			if row["type"] == "step" && row["step"] == next {
				position, _ = row["position"].(int)
			}
			return nil
		}, native)
		if err != nil || position == 0 {
			// In particular, reaching an already committed step only emits end,
			// even if another writer supplied precisely the same answer.
			if err := ctx.Err(); err != nil && !admitted {
				return err
			}
			if !admitted && localSameBook(dir, original) == nil {
				if latest, latestPrefix, verifyErr := readBook(); verifyErr == nil {
					if task != nil && err != nil && latest.Digest == h.Digest && len(latest.States) == len(h.States) {
						if adoption.data != nil {
							return fmt.Errorf("Step %d was not recorded: the local rule did not accept the resident's action and data", next)
						}
						return fmt.Errorf("Step %d was not recorded: %w", next, err)
					}
					return prior(latest, latestPrefix)
				}
			}
			return localUnconfirmedDecision(next)
		}
		if err := localSameBook(dir, original); err != nil {
			return localUnconfirmedDecision(next)
		}
		written, err := e.history(dir, w)
		if err != nil {
			return localUnconfirmedDecision(next)
		}
		index := slices.IndexFunc(written.Events, func(event timeline.Event) bool {
			return event.Kind == "step" && event.Step == next && event.Position == position && bytes.Equal(event.Payload, recorded)
		})
		if index < 0 {
			return localUnconfirmedDecision(next)
		}
		if outcome != nil {
			*outcome = LocalDecisionOutcome{Step: next, Confirmed: true}
		}
		if binding != nil && binding.replyReceipt != nil {
			binding.replyReceipt.seen = written
		}
		if task != nil && (task.Adopt != nil || task.Direct != nil) {
			action := adoption.Suggestion.Action
			if task.Direct != nil {
				action = task.Direct.Action
			}
			*receipt = LocalActionReceipt{
				World: world, History: history, Step: next, Position: position,
				Digest: written.Events[index].Digest, Law: taskOffer.Law, Action: action,
			}
		}
		return nil
	})
}

// Match the previously verified state and its final native event at the same
// position, not merely the step number of a later head in the same directory.
func localContainsPrefix(original, current timeline.History) bool {
	head := len(original.States) - 1
	if len(current.States) <= head || !bytes.Equal(current.States[head], original.States[head]) {
		return false
	}
	last := len(original.Events) - 1
	if last < 0 { // No event after genesis has been recorded yet.
		return true
	}
	if len(current.Events) <= last {
		return false
	}
	seen, now := original.Events[last], current.Events[last]
	return seen.Step == now.Step && seen.Position == now.Position && seen.Kind == now.Kind &&
		seen.Digest == now.Digest && seen.Parent == now.Parent && bytes.Equal(seen.Payload, now.Payload)
}

func localDecisionSeatReady(dir string, at *int) error {
	err := localSeatUnconnected(dir)
	if err != nil && at != nil && !errors.Is(err, modelUnavailable) {
		return localUnconfirmedDecision(*at + 1)
	}
	return err
}

// Refuse pre-existing provider connections before presenting a question.
// The ordinary run action checks again before writing.
func localSeatUnconnected(dir string) error {
	if err := cleanPath(filepath.Dir(dir), ".control", filepath.Base(dir)); err != nil {
		return err
	}
	if _, err := os.Lstat(meta(dir, "seat.json")); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return modelUnavailable
	}
	return nil
}

func localBookIdentity(dir string) (os.FileInfo, error) {
	info, _, err := captureLocalBook(dir, false)
	return info, err
}

func captureLocalBook(dir string, withPhysicalID bool) (os.FileInfo, string, error) {
	// File.Stat captures the actual file ID on Windows instead of leaving
	// os.SameFile to resolve a saved pathname after the question was asked.
	book, err := os.Open(dir)
	if err != nil {
		return nil, "", err
	}
	defer book.Close()
	info, err := book.Stat()
	if err != nil || !withPhysicalID {
		return info, "", err
	}
	id, err := localDecisionPhysicalID(book, info)
	return info, id, err
}

func localSameBook(dir string, original os.FileInfo) error {
	worldDir := filepath.Dir(dir)
	if err := cleanPath(filepath.Dir(worldDir), filepath.Base(worldDir), filepath.Base(dir)); err != nil {
		return err
	}
	current, err := localBookIdentity(dir)
	if err != nil {
		return err
	}
	if !os.SameFile(original, current) {
		return staleLocalHead
	}
	return nil
}
