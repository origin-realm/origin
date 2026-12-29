package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/cmd/origin-world/packs"
)

func personalSeatTerminals(in io.Reader, out, notes io.Writer) bool {
	input, inputOK := in.(*os.File)
	output, outputOK := out.(*os.File)
	diagnostic, diagnosticOK := notes.(*os.File)
	return inputOK && outputOK && diagnosticOK && sitTerminal(input) && sitTerminal(output) && sitTerminal(diagnostic)
}

type personalSeatPhase int

const (
	personalOpening personalSeatPhase = iota
	personalFirst
	personalQuestion
	personalSent
	personalRecorded
	personalLeaving
	personalLeft
)

const personalLineLimit = entry.LocalReplyLimit + 128

// The existing seat does the only authoritative send/read handshake. Its I/O
// can outlive cancellation, so never hold mu across console reads or writes.
type personalSeatFront struct {
	ctx        context.Context
	in         *bufio.Reader
	out, notes io.Writer
	allowLeave bool

	mu      sync.Mutex
	closed  bool
	phase   personalSeatPhase
	turn    string
	turns   map[string]bool
	choice  string
	pending []byte
	memory  packs.SensoryPersonalMemory
}

func newPersonalSeatFront(ctx context.Context, in io.Reader, out, notes io.Writer, notice bool) *personalSeatFront {
	phase := personalFirst
	if notice {
		phase = personalOpening
	}
	return &personalSeatFront{ctx: ctx, in: bufio.NewReaderSize(in, personalLineLimit+2), out: out, notes: notes,
		allowLeave: notice, phase: phase, turns: make(map[string]bool)}
}

// Check the object boundary and reject duplicate keys without rewriting the
// resident's original line. Unknown combinations are refused by each caller.
func personalSeatObject(body []byte) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(body))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') || !utf8.Valid(body) {
		return nil, fmt.Errorf(`Only complete UTF-8 JSON objects are accepted`)
	}
	fields := make(map[string]json.RawMessage)
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] != nil {
			return nil, fmt.Errorf(`The reply object has invalid or duplicate fields`)
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return nil, err
		}
		fields[name] = value
	}
	if _, err := d.Token(); err != nil || d.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf(`Only one complete JSON object is accepted`)
	}
	return fields, nil
}

func personalSeatString(raw json.RawMessage) string {
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return value
}

func (p *personalSeatFront) send(body []byte) error {
	if err := p.ctx.Err(); err != nil {
		return err
	}
	fields, err := personalSeatObject(body)
	if err != nil {
		return err
	}
	// A truncated terminal write must never be counted as a delivered card or receipt.
	if err := writeDecisionLine(p.out, body); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return context.Canceled
	}
	switch {
	case p.phase == personalOpening && len(fields) == 1 && personalSeatString(fields["seat_notice"]) != "":
		p.phase = personalFirst
		return nil
	case p.phase == personalSent && len(fields) == 1 && personalSeatString(fields["recorded"]) == p.turn:
		p.phase = personalRecorded
		return nil
	case p.phase == personalLeaving && len(fields) == 2 && personalSeatString(fields["left"]) == p.turn &&
		personalSeatString(fields["notice"]) != "":
		p.phase = personalLeft
		return nil
	case (p.phase == personalFirst || p.phase == personalRecorded) && len(fields) == 2 && fields["question"] != nil:
		turn := personalSeatString(fields["turn"])
		if turn == "" || p.turns[turn] {
			return fmt.Errorf(`Live question number is missing or has already been used; stopping recording`)
		}
		if err := p.memory.AcceptQuestion(fields["question"], p.choice); err != nil {
			return err
		}
		p.turns[turn] = true
		p.turn, p.phase = turn, personalQuestion
		return nil
	default:
		return fmt.Errorf(`The personal console received a non-consecutive frame from the original seat; stopping recording`)
	}
}

func (p *personalSeatFront) Read(dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	for {
		if err := p.ctx.Err(); err != nil {
			return 0, err
		}
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return 0, context.Canceled
		}
		if len(p.pending) != 0 {
			n := copy(dst, p.pending)
			p.pending = p.pending[n:]
			p.mu.Unlock()
			return n, nil
		}
		awaitsInput := p.phase == personalQuestion
		p.mu.Unlock()
		if !awaitsInput {
			return 0, fmt.Errorf(`No live question for this turn has been displayed; no reply sent`)
		}

		line, err := p.in.ReadSlice('\n')
		if err != nil {
			if err == io.EOF && len(line) == 0 {
				return 0, io.EOF
			}
			return 0, fmt.Errorf(`Did not read a complete, size-limited original reply for this turn; no reply sent`)
		}
		if err := p.ctx.Err(); err != nil {
			return 0, err // The blocked terminal read may have completed after expiry.
		}
		body := bytes.TrimSuffix(line[:len(line)-1], []byte{'\r'})
		if len(body) > personalLineLimit || !utf8.Valid(body) {
			return 0, fmt.Errorf(`Input for this turn must be one size-limited UTF-8 line; no reply sent`)
		}
		words := strings.Fields(string(body))
		if len(words) != 0 && words[0] == "?" {
			if err := p.look(words[1:]); err != nil {
				return 0, err
			}
			continue
		}
		if err := p.prepareReply(body, line); err != nil {
			return 0, err
		}
	}
}

func (p *personalSeatFront) prepareReply(body, line []byte) error {
	fields, err := personalSeatObject(body)
	if err != nil {
		return fmt.Errorf(`A direct reply must use the complete original line for the turn shown in the live question; a bare action will not be matched to a question: %w`, err)
	}
	turn := personalSeatString(fields["turn"])
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.ctx.Err() != nil {
		return context.Canceled
	}
	if p.phase != personalQuestion || len(fields) != 2 || turn != p.turn {
		return fmt.Errorf(`Original reply question number does not match; do not renumber or resubmit`)
	}
	if bytes.Equal(fields["leave"], []byte("true")) {
		if !p.allowLeave {
			return fmt.Errorf(`--resident-notice was not explicitly selected for this run; no leave request sent`)
		}
		p.phase = personalLeaving
	} else {
		reply, err := personalSeatObject(fields["reply"])
		if err != nil || len(reply) != 1 || !p.memory.Offers(personalSeatString(reply["choice"])) {
			return fmt.Errorf(`Accepts only one choice for the resident's current question or a leave request with the same turn number; no reply sent`)
		}
		p.choice = personalSeatString(reply["choice"])
		p.phase = personalSent
	}
	p.pending = bytes.Clone(line)
	return nil
}

func (p *personalSeatFront) look(args []string) error {
	var anchor int
	if len(args) == 1 {
		anchor, _ = strconv.Atoi(args[0])
	}
	p.mu.Lock()
	if p.closed || p.ctx.Err() != nil {
		p.mu.Unlock()
		return context.Canceled
	}
	var view string
	if len(args) > 1 || (len(args) == 1 && anchor <= 0) {
		view = "Accepts only ? or ? N (N is a live question number seen in this run).\n"
	} else {
		var err error
		view, err = p.memory.Report(anchor)
		if err != nil {
			view = err.Error() + "\n"
		}
	}
	p.mu.Unlock()
	if err := p.ctx.Err(); err != nil {
		return err
	}
	n, err := io.WriteString(p.notes, view)
	if err == nil && n != len(view) {
		return io.ErrShortWrite
	}
	return err
}

func (p *personalSeatFront) finish() {
	p.mu.Lock()
	p.closed = true
	phase := p.phase
	p.mu.Unlock()
	if p.ctx.Err() != nil {
		return // Do not wait on another terminal write after cancellation.
	}
	switch phase {
	case personalLeft:
		fmt.Fprintln(p.notes, `Received the complete left line with the matching turn number; leave confirmed.`)
	case personalRecorded:
		fmt.Fprintln(p.notes, `Last action recorded; no adjacent next live question was verified locally, so whether the world approved or refused it is unknown.`)
	case personalSent:
		fmt.Fprintln(p.notes, `Could not verify the recorded vote for the last action locally; whether it was recorded is unknown. If the screen shows a complete vote with the same turn number, use that line. Do not resubmit.`)
	case personalLeaving:
		fmt.Fprintln(p.notes, `Could not verify a complete left line with the matching turn number locally. If the screen shows a complete confirmation with the same number, use that line. Do not resend.`)
	}
}
