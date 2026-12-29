package entry

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const localSeatFrameLimit = LocalReplyLimit + 128

const localSeatLeaveNotice = `If you do not want to continue, you may send one line: {"turn":"turn of the current live question","leave":true}. No reason or signature is needed. Use the real question's turn even if you tried a trial. Departure is confirmed only after a complete same-turn line with left is received; it is not a world receipt and does not undo earlier real answers. Closing stdin (EOF) only disconnects you; it does not confirm departure.`

func localSeatPublicNotice(question any) ([]byte, error) {
	notice := "Send a final response as one UTF-8 JSON line terminated by LF or CRLF. The outer object must contain exactly turn and reply; use the turn value shown for the current live question on this connection, and put in reply the response object required by that question's original seat."
	if guide, ok := question.(pack.LocalReplyGuide); ok {
		if syntax := guide.LocalReplyGuide(); syntax != "" {
			notice += " Original seat format for the first live question: " + syntax
		}
	}
	return json.Marshal(struct {
		Notice string `json:"seat_notice"`
	}{notice + " " + localSeatLeaveNotice})
}

var localSeatLeaveRequested = errors.New("local decision seat: leave requested")

// ErrLocalDecisionSeatLeft means the host observed a successful write of the
// leave confirmation. It does not mean a world action was recorded.
var ErrLocalDecisionSeatLeft = errors.New("local decision seat: left")

// RunLocalDecisionSeat uses one live, trusted local connection. The caller
// exposes only the public frames, not the host process, its diagnostics or
// the original book. No grant or outstanding answer survives this process.
// The caller owns the streams and must close them on return: cancellation
// can stop admission without interrupting a blocked read or send.
func (e Engine) RunLocalDecisionSeat(ctx context.Context, world, history, binding string, turns int, allowTrial bool, in io.Reader, send func([]byte) error) error {
	return e.runLocalDecisionSeat(ctx, world, history, binding, turns, allowTrial, false, in, send)
}

// RunLocalDecisionSeatWithNotice announces the public reply and leave conventions once,
// just before the first real question. Opt in only if the reader expects it.
func (e Engine) RunLocalDecisionSeatWithNotice(ctx context.Context, world, history, binding string, turns int, allowTrial bool, in io.Reader, send func([]byte) error) error {
	return e.runLocalDecisionSeat(ctx, world, history, binding, turns, allowTrial, true, in, send)
}

func (e Engine) runLocalDecisionSeat(ctx context.Context, world, history, binding string, turns int, allowTrial, residentNotice bool, in io.Reader, send func([]byte) error) error {
	if !filepath.IsAbs(e.Root) || !valid(history) || turns < 1 || e.Worlds != nil ||
		len(e.installedWorlds) == 0 || in == nil || send == nil {
		return bad("Resuming requires explicit selection of an installed seat, the absolute path to the original ledger, a history, and a positive number of turns")
	}
	deadline, bounded := ctx.Deadline()
	if !bounded {
		return bad("Resuming requires an explicitly selected expiration time")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	program, err := e.selectProgram(world)
	if err != nil {
		return err
	}
	if binding == "" || e.localDecisionBindingSeat(program.seat) != binding {
		return bad("Resuming requires explicit selection of the version of the original local decision seat installed for this world")
	}
	e.Root, err = filepath.Abs(e.Root)
	if err != nil {
		return err
	}
	dir := filepath.Join(e.Root, world, history)
	if err := timeline.CheckPortableDirectory(dir); err != nil {
		return err
	}
	original, physical, err := captureLocalBook(dir, true)
	if err != nil {
		return err
	}
	// Reuse verification only for exact bytes within this connection. Each
	// offer, trial and readback still opens and checks the current book.
	reader := program.newReader()
	cut, err := reader.Verify(dir)
	if err != nil {
		return err
	}
	var writer *timeline.Session
	if turns > 1 && program.seat.NativeRecord && program.law.WriterFactory() != nil {
		writer = program.newWriter().WithParkedWriter()
	}
	// Keep the encoded input produced by the existing seat, without decoding
	// the world's private state or calling its record function a second time.
	// The native writer still makes every admission and exact readback check.
	var recordedInput []byte
	var currentComparison, previousComparison *localSeatComparison
	var offered pack.LocalChoice
	question := program.seat.Question
	program.seat.Question = func(step int, previous []byte) (pack.LocalChoice, error) {
		choice, err := question(step, previous)
		if err == nil {
			// A trial records against the original offer but not the true
			// write tracker. Only the detached trial projection advances.
			offered = choice
			record, recordBound := choice.Record, choice.RecordBound
			choice.Record = func(reply []byte) ([]byte, error) {
				var input []byte
				var err error
				if currentComparison == nil {
					input, err = record(reply)
				} else if recordBound == nil || !currentComparison.trial.sameComparisonClaim(currentComparison.plan) {
					return nil, staleLocalHead
				} else {
					input, err = recordBound(reply, currentComparison.frame)
				}
				recordedInput = bytes.Clone(input)
				return input, err
			}
		}
		return choice, err
	}
	if residentNotice {
		sendPublic := send
		pending := true
		send = func(body []byte) error {
			if pending {
				notice, err := localSeatPublicNotice(offered.Question)
				if err != nil {
					return err
				}
				if err := sendPublic(notice); err != nil {
					return err
				}
				pending = false
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			return sendPublic(body)
		}
	}
	stream := bufio.NewReaderSize(in, localSeatFrameLimit+2)
	for turn := 0; turn < turns; turn++ {
		at := len(cut.States) - 1
		// Open and project the pinned turn once. The live exchange does
		// not issue a deferred mark merely to redeem it in the same host.
		turnBinding := localDecisionBinding{
			selected: &program,
			live:     &localDecisionLiveCut{physical: physical, digest: cut.Digest, reader: reader, writer: writer},
		}
		id := nonce()
		recordedInput, currentComparison = nil, nil
		exchangeStarted := false
		err := e.decideLocal(ctx, world, history, &at, func(public []byte) ([]byte, error) {
			exchangeStarted = true
			var trial *localSeatTrial
			if allowTrial && program.seat.NativeRecord && at+1 < program.world.Steps && offered.Record != nil &&
				offered.Trial != nil && offered.Trial.Next != nil && offered.Trial.Valid != nil {
				check := func() error { return checkLocalSeatTrialCut(ctx, dir, original, reader, at, cut.Digest) }
				trial = newLocalSeatTrial(dir, physical, binding, at, cut.Digest, offered, check)
			}
			var grant *localSeatComparisonGrant
			if turn+1 < turns && trial != nil {
				mark := localDecisionMark(e.Root, world, history, physical, binding, at, cut.Digest, public)
				grant = newLocalSeatComparisonGrant(trial, mark, binding, cut.Digest, id, at, deadline)
			}
			deliver := send
			if previousComparison != nil {
				deliver = func(body []byte) error {
					// Do not release a comparison through a successor which
					// stopped being the authorized live question.
					if err := checkLocalSeatTrialCut(ctx, dir, original, reader, at, cut.Digest); err != nil {
						return err
					}
					return send(body)
				}
			}
			return exchangeLocalSeatTurn(ctx, stream, deliver, id, public, trial, grant, previousComparison.result(public), &currentComparison, residentNotice)
		}, nil, nil, &turnBinding)
		// An absent question ends the seat normally. Once the exchange
		// starts, the same error from the stream or recorder is a failure.
		if !exchangeStarted && errors.Is(err, noLocalDecision) {
			return nil
		}
		if err != nil {
			if err != localSeatLeaveRequested {
				return err
			}
			receipt := []byte(`{"left":"` + id + `","notice":"Seat left; this departure did not submit a world action. Previously recorded responses are not withdrawn."}`)
			if err := localSeatIO(ctx, func() error { return send(receipt) }); err != nil {
				return err
			}
			return ErrLocalDecisionSeatLeft
		}
		if err := localSeatIO(ctx, func() error { return send([]byte(`{"recorded":"` + id + `"}`)) }); err != nil {
			return err
		}
		if turn+1 == turns {
			return nil
		}
		// Resume confirmed our write. Do not silently take over a later,
		// replaced, or separately written cut as the next turn of this grant.
		next, prefix, err := reader.VerifyPrefix(dir, at)
		if err != nil || prefix != cut.Digest || len(next.States) != at+2 ||
			len(next.Events) != len(cut.Events)+1 || localSameBook(dir, original) != nil {
			return staleLocalHead
		}
		event := next.Events[len(next.Events)-1]
		if event.Kind != "step" || event.Step != at+1 || event.Digest != next.Digest || !bytes.Equal(event.Payload, recordedInput) {
			return staleLocalHead
		}
		previousComparison = nil
		if currentComparison != nil && currentComparison.confirmed(event.Payload) {
			previousComparison = currentComparison
		}
		cut = next
	}
	return nil
}

func exchangeLocalSeatTurn(ctx context.Context, stream *bufio.Reader, send func([]byte) error, id string, public []byte,
	trial *localSeatTrial, grant *localSeatComparisonGrant, comparison *localSeatComparisonResult, pending **localSeatComparison,
	allowLeave bool) ([]byte, error) {
	const afterTrialNotice = "Only a final answer or leaving the seat is allowed; another trial will end this session without writing to the real ledger."
	var guide string
	if trial != nil {
		leaveGuide := "Stop answering and close stdin (EOF) to leave; do not send any other action."
		if allowLeave {
			leaveGuide = "To receive confirmation that you left, send leave with the same turn as described at the start; closing input alone will not produce confirmation."
		}
		guide = "Send a final response as one JSON line terminated by LF or CRLF. The outer object must contain exactly turn and reply; use the value of turn shown for this live question on this connection."
		if syntax := trial.offered.Trial.ReplyGuide; syntax != "" {
			guide += " " + syntax
		}
		guide += " " + leaveGuide
	}
	var replyNotice string
	var option *localSeatTrialOption
	if trial != nil && trial.available() {
		var comparisonNotice string
		if grant != nil {
			comparisonNotice = ` Want to settle your real answer before seeing a comparison? Keep the original turn from request and replace the try item with "ask_compare":true to ask; asking does not write to the ledger or use the trial, and the original deadline continues to run.`
		}
		option = &localSeatTrialOption{
			Request: map[string]string{"turn": id, "try": "one action listed for this question"},
			Notice: "This question allows at most one trial. A hypothetical is not a receipt, does not write to the real ledger or consume a real turn, and the original deadline continues to run." +
				comparisonNotice + " After review: " + afterTrialNotice + " " + guide,
		}
	} else if guide != "" {
		replyNotice = "This question cannot currently be tried. " + guide
	}
	frame, err := json.Marshal(struct {
		Turn        string                     `json:"turn"`
		Question    json.RawMessage            `json:"question"`
		Trial       *localSeatTrialOption      `json:"optional_trial,omitempty"`
		ReplyNotice string                     `json:"reply_notice,omitempty"`
		Comparison  *localSeatComparisonResult `json:"prior_comparison,omitempty"`
	}{id, public, option, replyNotice, comparison})
	if err != nil {
		return nil, err
	}
	answer, err := readLocalSeatTurn(ctx, stream, send, id, frame, allowLeave)
	if err != nil {
		return nil, err
	}
	asked := answer.askComparison
	if asked {
		if option == nil || grant == nil {
			return nil, bad("No comparison is available for this turn; nothing was written to the real ledger")
		}
		offer, err := json.Marshal(struct {
			Turn  string                    `json:"turn"`
			Offer *localSeatComparisonGrant `json:"comparison_offer"`
		}{id, grant})
		if err != nil {
			return nil, err
		}
		answer, err = readLocalSeatTurn(ctx, stream, func(body []byte) error {
			if err := trial.check(); err != nil {
				return err
			}
			if !trial.available() {
				return bad("No comparison is available for this turn; nothing was written to the real ledger")
			}
			return send(body)
		}, id, offer, allowLeave)
		if err != nil {
			return nil, err
		}
		if answer.askComparison {
			return nil, bad("A comparison receipt has already been provided for this turn; nothing was written to the real ledger")
		}
	}
	if answer.comparison != nil {
		if !asked {
			return nil, bad("Ask for this turn's comparison first; nothing was written to the real ledger")
		}
		plan, take, err := grant.prepare(ctx, trial, id, answer)
		if err != nil {
			return nil, err
		}
		*pending = plan
		return take, nil
	}
	if answer.choice == "" {
		return answer.reply, nil
	}
	if option == nil {
		return nil, bad("No trial is available for this turn; nothing was written to the real ledger")
	}
	next, err := trial.project(ctx, answer.choice)
	if err != nil {
		return nil, err
	}
	frame, err = json.Marshal(struct {
		Turn        string          `json:"turn"`
		Next        json.RawMessage `json:"hypothetical_next"`
		ReplyNotice string          `json:"reply_notice,omitempty"`
	}{id, next, "This is a hypothetical next question and was not written to the ledger; the final answer must still use the turn from this live question." + afterTrialNotice + guide})
	if err != nil {
		return nil, err
	}
	if err := trial.check(); err != nil {
		return nil, err
	}
	answer, err = readLocalSeatTurn(ctx, stream, send, id, frame, allowLeave)
	if err != nil {
		return nil, err
	}
	if answer.choice != "" || answer.comparison != nil || answer.askComparison {
		return nil, bad("A question can be tried only once; nothing was written to the real ledger")
	}
	return answer.reply, nil
}

type localSeatTrialOption struct {
	Request map[string]string `json:"request"`
	Notice  string            `json:"notice"`
}

type localSeatAnswer struct {
	reply         []byte
	choice        string
	askComparison bool
	comparison    *localSeatComparisonChoice
	frame         []byte
}

func readLocalSeatTurn(ctx context.Context, stream *bufio.Reader, send func([]byte) error, id string, frame []byte, allowLeave bool) (localSeatAnswer, error) {
	var answer localSeatAnswer
	err := localSeatIO(ctx, func() error {
		if err := send(frame); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		var err error
		answer, err = readLocalSeatFrame(stream, id, allowLeave)
		return err
	})
	if err != nil {
		return localSeatAnswer{}, err
	}
	return answer, nil
}

func readLocalSeatFrame(stream *bufio.Reader, id string, allowLeave bool) (localSeatAnswer, error) {
	line, err := stream.ReadSlice('\n')
	if errors.Is(err, io.EOF) {
		if allowLeave && len(line) == 0 {
			return localSeatAnswer{}, bad("Resume input closed before an answer or leave request for this question was received; do not resubmit an old answer")
		}
		return localSeatAnswer{}, bad("Resume did not receive a complete one-line answer; do not resubmit an old answer")
	}
	if errors.Is(err, bufio.ErrBufferFull) || len(line) > localSeatFrameLimit+2 {
		return localSeatAnswer{}, bad("The resumed answer exceeds the size limit")
	}
	if err != nil {
		return localSeatAnswer{}, err
	}
	line = bytes.TrimSuffix(line[:len(line)-1], []byte{'\r'})
	var fields map[string]json.RawMessage
	var turn string
	invalid := bad("Resume accepts only an answer or trial carrying this turn's question ID; do not resubmit an old answer")
	if allowLeave {
		invalid = bad("Resume accepts only an answer, trial, or leave request carrying this turn's question ID; do not resubmit an old answer")
	}
	if len(line) > localSeatFrameLimit || !utf8.Valid(line) || object(line) != nil || json.Unmarshal(line, &fields) != nil ||
		len(fields) != 2 || json.Unmarshal(fields["turn"], &turn) != nil || turn != id {
		return localSeatAnswer{}, invalid
	}
	if allowLeave && bytes.Equal(fields["leave"], []byte("true")) {
		return localSeatAnswer{}, localSeatLeaveRequested
	}
	if reply, ok := fields["reply"]; ok {
		return localSeatAnswer{reply: reply}, nil
	}
	if bytes.Equal(fields["ask_compare"], []byte("true")) {
		return localSeatAnswer{askComparison: true}, nil
	}
	if raw, ok := fields["compare"]; ok {
		var comparison localSeatComparisonChoice
		if object(raw) != nil || strict(raw, &comparison) != nil || comparison.Take == "" || comparison.Against == "" {
			return localSeatAnswer{}, bad("Invalid comparison format; nothing was written to the real ledger")
		}
		return localSeatAnswer{comparison: &comparison, frame: bytes.Clone(line)}, nil
	}
	var choice string
	if json.Unmarshal(fields["try"], &choice) != nil || choice == "" {
		return localSeatAnswer{}, invalid
	}
	return localSeatAnswer{choice: choice}, nil
}

// A CLI pipe can block in either direction. Once cancelled, the host never
// uses the result; process exit closes its pipes without starting another I/O.
func localSeatIO(ctx context.Context, work func() error) error {
	done := make(chan error, 1)
	go func() {
		if err := ctx.Err(); err != nil {
			done <- err
			return
		}
		done <- work()
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		return err
	}
}
