package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

const defaultReplayEvery = 10

var errStop = errors.New("STOP present; no new actions")
var errHourGoal = errors.New("requested world hours completed")

func main() {
	if err := command(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func command(args []string) error {
	if len(args) == 0 || (args[0] != "run" && args[0] != "replay") {
		return errors.New("usage: genesis-ignite run|replay -dir <isolated directory>")
	}
	opts := flag.NewFlagSet(args[0], flag.ContinueOnError)
	dir := opts.String("dir", "", "required path to an existing isolated experiment directory")
	var interval *time.Duration
	var every, hours *uint64
	var mode *string
	var memoryVersion *int
	var testTide *bool
	if args[0] == "run" {
		interval = opts.Duration("interval", time.Minute, "wall time between world hours")
		every = opts.Uint64("replay-every", defaultReplayEvery, "world hours between independent replays")
		mode = opts.String("policy", "", "rules or memory (omit to resume recorded mode, or use rules in a new directory)")
		memoryVersion = opts.Int("memory-version", 0, "explicit memory algorithm version: 2 or 3")
		hours = opts.Uint64("hours", 0, "additional world hours; 0 means run until stopped")
		testTide = opts.Bool("test-tide", false, "use the 17-hour test tide in a new memory experiment")
	}
	if err := opts.Parse(args[1:]); err != nil {
		return err
	}
	if opts.NArg() != 0 {
		return errors.New("unexpected positional argument")
	}
	if strings.TrimSpace(*dir) == "" {
		return errors.New("-dir must name an existing isolated experiment directory")
	}
	root, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	if args[0] == "replay" {
		return replay(root)
	}
	if *interval <= 0 || *every == 0 {
		return errors.New("-interval and -replay-every must be positive")
	}
	var explicitMode, explicitVersion bool
	opts.Visit(func(f *flag.Flag) {
		explicitMode = explicitMode || f.Name == "policy"
		explicitVersion = explicitVersion || f.Name == "memory-version"
	})
	if explicitMode && *mode != policyRules && *mode != policyMemory {
		return errors.New("-policy accepts only rules or memory")
	}
	if explicitVersion && (*mode != policyMemory ||
		(*memoryVersion != walkerAdaptiveVersion && *memoryVersion != walkerEpochVersion)) {
		return errors.New("-memory-version accepts 2 or 3 and requires -policy memory")
	}
	if *testTide && *mode != policyMemory {
		return errors.New("-test-tide requires -policy memory")
	}
	options := policyOptions{mode: *mode, hours: *hours, version: *memoryVersion}
	if *testTide {
		options.curve = tideCurve{Period: 17, Low: 26, High: 461}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return runCove(ctx, root, *interval, *every, options)
}

type runner struct {
	dir          string
	sessions     string
	book         *journal
	interval     time.Duration
	replayEvery  uint64
	recapWritten uint64
	policy       policyOptions
	until        uint64
}

type policyOptions struct {
	mode    string
	hours   uint64
	curve   tideCurve
	version int
}

func run(ctx context.Context, dir string, interval time.Duration, every uint64) error {
	return runCove(ctx, dir, interval, every, policyOptions{mode: policyRules})
}

func runCove(ctx context.Context, dir string, interval time.Duration, every uint64, options policyOptions) error {
	if err := checkDirectory(dir, true); err != nil {
		return err
	}
	owner, err := writerLock(filepath.Join(dir, lockName))
	if err != nil {
		return fmt.Errorf("cannot obtain the writer lock (another run may be active): %w", err)
	}
	defer owner.Close()
	if err := checkDirectory(dir, true); err != nil {
		return err
	}
	if err := stopFile(dir); err != nil {
		if errors.Is(err, errStop) {
			return nil
		}
		return err
	}
	if _, err := os.Lstat(filepath.Join(dir, alarmName)); !errors.Is(err, os.ErrNotExist) {
		return errors.New("replay failure is latched; did not resume")
	}
	book, err := openJournal(dir, true)
	if errors.Is(err, errLedgerFormat) {
		return err
	}
	if err != nil {
		return alarm(dir, err)
	}
	defer book.file.Close()
	if options.mode == policyRules && book.study != nil {
		return errors.New("this experiment already learns; omit -policy or use -policy memory")
	}
	if options.version != 0 && book.study != nil && options.version != book.study.start.Version {
		return errors.New("existing memory algorithm differs; omit -memory-version to continue it")
	}
	if options.curve != (tideCurve{}) && (book.study != nil && book.study.start.Tide != options.curve ||
		book.study == nil && (book.steps != 0 || len(book.pending) != 0)) {
		return errors.New("cannot change the tide within an existing experiment; use a new empty directory")
	}
	if options.hours > 0 && (options.hours > 2000001 || book.steps+options.hours > 2000001) {
		return errors.New("requested hours go past the world clock limit")
	}
	packPath := filepath.Join(dir, packName)
	onDisk, err := os.ReadFile(packPath)
	if !book.started && err == nil {
		return alarm(dir, errors.New("world pack exists without a ledger; did not start over"))
	}
	if err := book.begin(); err != nil {
		return alarm(dir, err)
	}
	if errors.Is(err, os.ErrNotExist) && book.steps == 0 {
		if err := writeLatest(packPath, book.pack); err != nil {
			return err
		}
	} else if err != nil || !bytes.Equal(onDisk, book.pack) {
		return alarm(dir, errors.New("world pack differs from the ledger's world; did not resume"))
	}
	session, err := os.MkdirTemp(dir, sessionPrefix)
	if err != nil {
		return err
	}
	r := runner{dir: dir, sessions: session, book: book, interval: interval, replayEvery: every}
	r.policy = options
	if options.hours > 0 {
		r.until = book.steps + options.hours
	}
	return r.finish(r.loop(ctx))
}

func (r *runner) replayDue() bool {
	return r.book.needsReplay(r.book.checked, r.replayEvery)
}

func (r *runner) loop(ctx context.Context) error {
	declaration := r.book.realm.Realm()
	var next time.Time
	for {
		// Includes interruption after syncing the hour but before publishing
		// its replay receipt. A different interval cannot defer an outstanding gate.
		if r.replayDue() {
			if err := r.gate(ctx); err != nil {
				return err
			}
		}
		if r.until != 0 && r.book.steps >= r.until {
			if r.book.checked != r.book.steps {
				if err := r.gate(ctx); err != nil {
					return err
				}
			}
			return errHourGoal
		}
		if err := r.publish(false, false); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := stopFile(r.dir); err != nil {
			return err
		}
		if !next.IsZero() {
			if err := waitUntil(ctx, r.dir, next); err != nil {
				return err
			}
		}
		moment := spec.WorldMoment(r.book.steps)
		if moment > declaration.Time.Clock.End {
			return errors.New("reached the end of the world clock")
		}
		next = time.Now().Add(r.interval)
		if r.book.study == nil && r.policy.mode == policyMemory && len(r.book.pending) == 0 {
			version := r.policy.version
			if version == 0 {
				version = walkerAdaptiveVersion
			}
			if err := r.book.startWalkerVersion(r.policy.curve, version); err != nil {
				return err
			}
		}
		channel := kernel.NewSubmissionChannel(r.book.world)
		for _, sit := range declaration.Genesis.Residents {
			if err := r.seat(ctx, channel, sit, moment); err != nil {
				return err
			}
		}
		if err := stopFile(r.dir); err != nil {
			return err
		}
		if err := r.book.settleHour(moment, channel.Drain(moment), r.replayEvery); err != nil {
			return err
		}
	}
}

func (r *runner) seat(ctx context.Context, channel *kernel.SubmissionChannel, sit spec.DeclaredResident, moment spec.WorldMoment) error {
	request, err := requestFor(r.book.world, sit, moment, r.book.denied == 0)
	if err != nil {
		return err
	}
	attempt, err := resident.New(r.book.world, request, checkpointAt(filepath.Join(r.sessions, string(sit.EntityID)+".json")))
	if err != nil {
		return err
	}
	inputHash := attempt.Snapshot().InputHash
	var callErr error
	provider := seatOracle{ask: func(context.Context, *oracle.Petition) (string, error) {
		answer, err := r.ask(request, moment, inputHash)
		callErr = err
		return answer, err
	}}
	if _, err := attempt.Propose(ctx, provider); err != nil {
		if callErr != nil {
			return callErr
		}
		return err
	}
	_, err = attempt.Submit(ctx, channel)
	return err
}

func (r *runner) ask(request resident.Request, moment spec.WorldMoment, hash spec.Hash) (string, error) {
	if err := stopFile(r.dir); err != nil {
		return "", err
	}
	if r.book.study != nil && request.SelfID == walkerSeat {
		return r.chooseWalker(hash)
	}
	if previous, exists := r.book.pending[request.PrayerID]; exists {
		if previous.input != hash {
			return "", errors.New("resident input changed on resume")
		}
		return string(previous.action), nil
	}
	decision := ruleDecision{request.PrayerID, request.SelfID, moment, hash}
	if err := r.book.append(entry{Kind: "offline", Rule: &decision}, nil); err != nil {
		return "", err
	}
	return string(rule(decision.Seat, moment)), nil
}

type seatOracle struct {
	ask func(context.Context, *oracle.Petition) (string, error)
}

func (seatOracle) Name() string                  { return "blackstone-seat" }
func (seatOracle) Awaken(context.Context) error  { return nil }
func (seatOracle) Silence(context.Context) error { return nil }
func (o seatOracle) Commune(ctx context.Context, p *oracle.Petition) (*oracle.Revelation, error) {
	answer, err := o.ask(ctx, p)
	if err != nil {
		return nil, err
	}
	return &oracle.Revelation{Content: answer}, nil
}

func (seatOracle) CommuneStream(context.Context, *oracle.Petition) (<-chan oracle.Fragment, error) {
	return nil, errors.New("local decisions are not streamed")
}

func checkpointAt(path string) resident.Checkpoint {
	var revision uint64
	return func(expected uint64, record resident.Record) error {
		if expected != revision || record.Revision != revision+1 {
			return resident.ErrConflict
		}
		data, err := json.Marshal(record)
		if err != nil {
			return err
		}
		if err := writeLatest(path, data); err != nil {
			return err
		}
		revision = record.Revision
		return nil
	}
}

func stopFile(dir string) error {
	_, err := os.Lstat(filepath.Join(dir, "STOP"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return errStop
}

func waitUntil(ctx context.Context, dir string, deadline time.Time) error {
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	poll := time.NewTicker(500 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return stopFile(dir)
		case <-poll.C:
			if err := stopFile(dir); err != nil {
				return err
			}
		}
	}
}

func (r *runner) finish(reason error) error {
	if reason == nil {
		return nil
	}
	if errors.Is(reason, errReplay) {
		// Preserve the suspect ledger byte for byte.
		return errors.Join(alarm(r.dir, reason), r.publish(true, true))
	}
	if r.book.ioFailed {
		// The in-memory fold may be ahead of durable storage.
		return alarm(r.dir, reason)
	}
	err := r.book.append(entry{Kind: "stop", Stop: reason.Error()}, nil)
	err = errors.Join(err, r.publish(true, false))
	if errors.Is(reason, errStop) || errors.Is(reason, errHourGoal) || errors.Is(reason, context.Canceled) {
		return err
	}
	return errors.Join(reason, err)
}
