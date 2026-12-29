package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/origin-realm/origin/proto/spec"
)

const (
	proofName = "ignite-replay.json"
	alarmName = "ignite-replay-failed.md"
)

var errReplay = errors.New("independent replay failed")

type proof struct {
	At      time.Time `json:"verified_at"`
	Process int       `json:"replay_pid"`
	summary
}

// All comparable fields are computed independently. The digest covers
// even lines (timestamps and stop records) that make no deeds.
type summary struct {
	World           spec.Hash    `json:"worldpackage_pin"`
	Hours           uint64       `json:"hours"`
	Deeds           uint64       `json:"deeds_verified"`
	Actions         uint64       `json:"resident_actions_verified"`
	Denials         uint64       `json:"denials_recomputed"`
	FirstDenied     spec.EventID `json:"first_denial_event,omitempty"`
	FirstLaw        string       `json:"first_denial_law,omitempty"`
	FirstReason     string       `json:"first_denial_reason,omitempty"`
	LastEvent       spec.EventID `json:"last_verified_event"`
	Offline         uint64       `json:"rule_answers"`
	MemoryWitnesses int          `json:"memory_crossing_witnesses"`
	MemoryHours     uint64       `json:"memory_hours"`
	Bytes           int64        `json:"ledger_bytes"`
	Digest          string       `json:"ledger_sha256"`
}

func (j *journal) summary() summary {
	result := summary{
		World: j.world.Scripture(), Hours: j.steps, Deeds: j.deeds, Actions: j.actions, Denials: j.denied,
		FirstDenied: j.firstDenial.Event, FirstLaw: j.firstDenial.Law, FirstReason: j.firstDenial.Reason,
		LastEvent: j.lastEvent,
		Offline:   j.offline, Bytes: j.size, Digest: fmt.Sprintf("%x", j.digest.Sum(nil)),
	}
	if j.study != nil {
		result.MemoryHours = j.steps - uint64(j.study.start.From)
		if j.study.adaptive != nil {
			result.MemoryWitnesses = j.study.adaptive.witnesses
		}
	}
	return result
}

// A manual replay is read-only. Only the lock owner can publish a proof.
func replay(dir string) error {
	if err := checkDirectory(dir, false); err != nil {
		return err
	}
	book, err := openJournal(dir, false)
	if err != nil {
		return err
	}
	defer book.file.Close()
	if book.steps == 0 || book.actions == 0 {
		return errors.New("no resident actions to check")
	}
	if pack, err := os.ReadFile(filepath.Join(dir, packName)); err != nil || !bytes.Equal(pack, book.pack) {
		return errors.New("on-disk world pack differs from the replayed world pack")
	}
	return json.NewEncoder(os.Stdout).Encode(proof{time.Now(), os.Getpid(), book.summary()})
}

func (r *runner) gate(ctx context.Context) error {
	exe, err := os.Executable()
	if err != nil {
		return errors.Join(errReplay, err)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "replay", "-dir", r.dir)
	// The direct child is read-only and needs no inherited configuration.
	cmd.Env = []string{}
	data, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			// Never advance past an interrupted check. A subsequent launch
			// will retry this same boundary, with no stale proof accepted.
			return fmt.Errorf("replay interrupted at hour %d; retry on resume: %w", r.book.steps, ctx.Err())
		}
		return fmt.Errorf("%w at hour %d: replay subprocess failed: %v", errReplay, r.book.steps, err)
	}
	var got proof
	if json.Unmarshal(data, &got) != nil || got.Process == os.Getpid() || got.Process != cmd.Process.Pid ||
		got.At.IsZero() || got.summary != r.book.summary() {
		return fmt.Errorf("%w at hour %d: separate process computed a different ledger or set of outcomes", errReplay, r.book.steps)
	}
	if err := writeLatest(filepath.Join(r.dir, proofName), data); err != nil {
		return errors.Join(errReplay, err)
	}
	r.book.checked = got.Hours
	return nil
}

func alarm(dir string, reason error) error {
	text := fmt.Sprintf("# Replay failed: Blackstone Cove stopped\n\n%s. Preserve the ledger and last good replay receipt; resolve the discrepancy before resuming.\n", time.Now().Format(time.RFC3339))
	err := writeLatest(filepath.Join(dir, alarmName), []byte(text))
	// Early startup failures occur before there is a runner to publish.
	// Do not leave "running" or an unqualified old recap on disk.
	err = errors.Join(err, writeLatest(filepath.Join(dir, statusNoteName), []byte(text)), writeLatest(filepath.Join(dir, recapName), []byte(text)))
	// On a failed startup, invalidate the last good snapshot too.
	if view := readView(dir); view != nil {
		view.ReplayFailed, view.Stopped = true, true
		err = errors.Join(err, writeView(dir, *view))
	}
	return errors.Join(reason, err)
}
