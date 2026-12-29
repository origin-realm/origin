// Package witnessbook records observations, choices, and later outcomes in
// the native witness world. It neither performs nor authenticates external work.
package witnessbook

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/cmd/origin-world/internal/nativeio"
	"github.com/origin-realm/origin/cmd/origin-world/packs/witness"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// ErrCommitUnconfirmed means a write may already have committed. Read the
// original book before taking any further action; do not retry blindly.
var ErrCommitUnconfirmed = errors.New("witness write unconfirmed; read the original book before taking further action")

const world = "witness"

// Book is one caller-selected history in a local witness library. Use Open to
// construct it. It holds no pending work or independently persisted state.
type Book struct {
	engine entry.Engine
	owner  string
	limit  int
}

// Snapshot is a native-verified view of Step. Head and Digest describe the
// whole verified ledger. Cursor and Ticket are only issued at the current head.
type Snapshot struct {
	Step        int          `json:"step"`
	Head        int          `json:"head"`
	Digest      string       `json:"digest"`
	Status      string       `json:"status"`
	Observation *Observation `json:"observation,omitempty"`
	Choice      *Decision    `json:"choice,omitempty"`
	Receipt     *Receipt     `json:"receipt,omitempty"`
	Cursor      string       `json:"cursor,omitempty"`
	Ticket      string       `json:"ticket,omitempty"`
}

// Observation is a caller-supplied window, ordered oldest frame first.
type Observation struct {
	ID     int      `json:"id"`
	Frames [][]bool `json:"frames"`
}

// Decision identifies the native request and the observation it answered.
type Decision struct {
	Request     int    `json:"request"`
	Observation int    `json:"observation"`
	Kind        string `json:"kind"`
}

// Receipt records a supplied outcome for one native request.
type Receipt struct {
	Request int    `json:"request"`
	Result  string `json:"result"`
}

// Open verifies an existing witness history or starts an absent one at step
// zero. Owner is the native history name, not an identity or a credential.
// Use the same absolute library path when reopening in another process.
// If initialization could not be confirmed, reopen at that same location.
func Open(ctx context.Context, root, owner string) (*Book, error) {
	if root == "" || !nativeio.ValidName(owner) {
		return nil, errors.New("a library path and a valid witness history name are required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	program := entry.ResidentWorld(witness.LocalDecisionProgram)
	book := &Book{
		engine: entry.NewCompiledEngine(root, entry.Residences{}, []entry.CompiledWorld{program}),
		owner:  owner,
		limit:  program.New().Steps,
	}
	creating := false
	if _, err := os.Lstat(filepath.Join(root, world, owner)); errors.Is(err, os.ErrNotExist) {
		creating = true
		request := book.request()
		zero := 0
		request.To = &zero
		if err := book.engine.Do(ctx, "run", request, discard); err != nil {
			return nil, unconfirmed("initialize", zero, err)
		}
	} else if err != nil {
		return nil, err
	}
	if _, err := book.Read(ctx); err != nil {
		if creating {
			return nil, unconfirmed("initialize", 0, err)
		}
		return nil, err
	}
	return book, nil
}

// Read replays and verifies the current native head. A pending action created
// at that head has a recoverable Ticket, including after a fresh Open.
func (b *Book) Read(ctx context.Context) (Snapshot, error) {
	return b.read(ctx, b.request())
}

// ReadAt verifies the whole ledger and returns the view at one step. It
// issues no Cursor or Ticket for an older step.
func (b *Book) ReadAt(ctx context.Context, step int) (Snapshot, error) {
	request := b.request()
	request.At = &step
	return b.read(ctx, request)
}

// Observe appends one observation to an idle or closed book. The returned
// Cursor, not the observation's number, identifies it for Choose.
func (b *Book) Observe(ctx context.Context, frames [][]bool) (Snapshot, error) {
	current, err := b.Read(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if current.Status != "idle" && current.Status != "closed" {
		return Snapshot{}, errors.New("this witness book already has an unfinished observation or action")
	}
	if b.limit-current.Head < 3 {
		return Snapshot{}, errors.New("not enough witness steps remain for observation, choice, and possible receipt")
	}
	return b.write(ctx, current, nativeOperation{
		Op: "observe", At: current.Head, Frames: frames, Reading: "empty",
	}, func(next Snapshot) bool {
		return next.Cursor != "" && equalFrames(next.Observation.Frames, frames)
	})
}

// Choose records "act" or "skip" for the exact observation at cursor. An act
// returns a pending Ticket; a skip closes the observation without a Ticket.
func (b *Book) Choose(ctx context.Context, cursor, choice string) (Snapshot, error) {
	if choice != "act" && choice != "skip" {
		return Snapshot{}, errors.New("witness choice must be act or skip")
	}
	current, err := b.Read(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if cursor == "" || cursor != current.Cursor {
		return Snapshot{}, errors.New("cursor does not match this book's current offered observation")
	}
	if choice == "act" && b.limit-current.Head < 2 {
		return Snapshot{}, errors.New("not enough witness steps remain for the action and receipt")
	}

	// The native mark binds the exact question and physical journal. Confirm
	// the full head still agrees with the caller's cursor before answering it.
	var mark string
	err = b.engine.DeferLocalDecision(ctx, world, b.owner, current.Head, func(question []byte, binding string) error {
		var offered struct {
			Frames [][]bool `json:"frames"`
		}
		if err := json.Unmarshal(question, &offered); err != nil {
			return err
		}
		if !equalFrames(offered.Frames, current.Observation.Frames) {
			return errors.New("native question differs from the current observation")
		}
		mark = binding
		return nil
	})
	if err != nil {
		return Snapshot{}, err
	}
	latest, err := b.Read(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if mark == "" || latest.Cursor != cursor {
		return Snapshot{}, errors.New("offered observation changed before choice")
	}

	delivered := false
	err = b.engine.ResumeLocalDecision(ctx, world, b.owner, current.Head, mark, func() ([]byte, error) {
		delivered = true
		return []byte(`{"choice":"` + choice + `"}`), nil
	})
	if err != nil {
		if delivered {
			return Snapshot{}, unconfirmed("choose", current.Head+1, err)
		}
		return Snapshot{}, err
	}
	return b.confirm(ctx, "choose", current.Head+1, func(next Snapshot) bool {
		if !delivered || next.Choice == nil || next.Choice.Request != next.Step ||
			next.Choice.Observation != current.Observation.ID || next.Choice.Kind != choice || next.Receipt != nil {
			return false
		}
		return choice == "act" && next.Ticket != "" || choice == "skip" && next.Status == "closed"
	})
}

// Settle records an already observed "success", "failure", or "unseen" for
// the exact pending action. The ticket is a consistency check, not authority
// to execute the action or proof that the supplied result is authentic.
func (b *Book) Settle(ctx context.Context, ticket, result string) (Snapshot, error) {
	if result != "success" && result != "failure" && result != "unseen" {
		return Snapshot{}, errors.New("witness result must be success, failure, or unseen")
	}
	current, err := b.Read(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if ticket == "" || ticket != current.Ticket {
		return Snapshot{}, errors.New("ticket does not match this book's current pending action")
	}
	return b.write(ctx, current, nativeOperation{
		Op: "settle", At: current.Head, Request: current.Choice.Request, Result: result,
	}, func(next Snapshot) bool {
		return next.Status == "closed" && next.Receipt != nil &&
			next.Receipt.Request == current.Choice.Request && next.Receipt.Result == result
	})
}

func (b *Book) request() entry.Request {
	return entry.Request{World: world, History: b.owner}
}

func (b *Book) read(ctx context.Context, request entry.Request) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	var current Snapshot
	err := b.engine.Do(ctx, "show", request, func(row entry.Row) error {
		head, headOK := row["head"].(int)
		step, stepOK := row["step"].(int)
		digest, _ := row["digest"].(string)
		if row["verified"] != true || !headOK || !stepOK || !nativeio.ValidNativeRoot(digest) {
			return errors.New("native witness ledger did not return a verified view")
		}
		raw, err := json.Marshal(row["state"])
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &current); err != nil {
			return err
		}
		current.Step, current.Head, current.Digest = step, head, digest
		return nil
	})
	if err != nil {
		return Snapshot{}, err
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	if current.Status == "" {
		return Snapshot{}, errors.New("native witness ledger did not return a status")
	}
	if current.Step != current.Head {
		return current, nil
	}
	if current.Status == "offered" && current.Observation != nil && current.Observation.ID == current.Head {
		current.Cursor = b.binding("observation", current)
	}
	if current.Status == "pending" && current.Choice != nil && current.Choice.Request == current.Head {
		current.Ticket = b.binding("receipt", current)
	}
	return current, nil
}

func (b *Book) binding(purpose string, current Snapshot) string {
	fields := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%d\x00%s",
		purpose, b.engine.Root, world, b.owner, current.Head, current.Digest)
	return fmt.Sprintf("witnessbook/v1:%x", sha256.Sum256([]byte(fields)))
}

type nativeOperation struct {
	Op      string   `json:"op"`
	At      int      `json:"at"`
	Frames  [][]bool `json:"frames,omitempty"`
	Reading string   `json:"reading,omitempty"`
	Request int      `json:"request,omitempty"`
	Result  string   `json:"result,omitempty"`
}

func (b *Book) write(ctx context.Context, current Snapshot, op nativeOperation, matches func(Snapshot) bool) (Snapshot, error) {
	event, err := json.Marshal(op)
	if err != nil {
		return Snapshot{}, err
	}
	request := b.request()
	request.Input, err = json.Marshal(map[string]string{"event": string(event)})
	if err != nil {
		return Snapshot{}, err
	}
	step := current.Head + 1
	request.To = &step
	wroteStep := false
	err = b.engine.RunWithExpectedRoot(ctx, request, current.Digest, func(row entry.Row) error {
		wroteStep = wroteStep || row["type"] == "step" && row["step"] == step
		return nil
	})
	if err != nil {
		if errors.Is(err, timeline.ErrRootChanged) {
			return Snapshot{}, err // The native writer rejected the root under its lock, before appending.
		}
		return Snapshot{}, unconfirmed(op.Op, step, err)
	}
	if !wroteStep {
		return Snapshot{}, unconfirmed(op.Op, step, nil)
	}
	return b.confirm(ctx, op.Op, step, matches)
}

func (b *Book) confirm(ctx context.Context, op string, step int, matches func(Snapshot) bool) (Snapshot, error) {
	next, err := b.Read(ctx)
	if err != nil || next.Head != step || !matches(next) {
		return Snapshot{}, unconfirmed(op, step, err)
	}
	return next, nil
}

func unconfirmed(op string, step int, cause error) error {
	return fmt.Errorf("%s at step %d: %w", op, step, errors.Join(ErrCommitUnconfirmed, cause))
}

func equalFrames(left, right [][]bool) bool {
	return slices.EqualFunc(left, right, func(a, b []bool) bool { return slices.Equal(a, b) })
}

func discard(entry.Row) error { return nil }
