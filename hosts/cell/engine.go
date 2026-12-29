package sensory

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/nous/resident/attemptstore"
	"github.com/origin-realm/origin/proto/spec"
	rules "github.com/origin-realm/origin/worldpack/sensory"
)

const configName = "experiment.json"

// Paths are the fixed children of one output directory.
type Paths struct{ Root, Aion, World, Attempts, Memory, Config string }

// OutputPaths names every file this example is allowed to touch.
func OutputPaths(root string) Paths {
	return Paths{
		Root:     root,
		Aion:     filepath.Join(root, "aion.json"),
		World:    filepath.Join(root, "world.jsonl"),
		Attempts: filepath.Join(root, "attempts"),
		Memory:   filepath.Join(root, "memory.jsonl"),
		Config:   filepath.Join(root, configName),
	}
}

type Execution = rules.Execution
type Receipt = rules.Receipt

func PlanFor(config Config) (Execution, error) { return rules.PlanFor(config) }

func PlanWithField(config Config, field Field) (Execution, error) {
	return rules.PlanWithField(config, field)
}

// RunResult is one complete or paused execution.
type RunResult struct {
	ProviderCalls           int
	RestoredWithoutProvider bool
	Receipts                []Receipt
	Memory                  Memory
	State                   State
	History                 []chronos.AionDecree
}

// CreateOutput seals one configuration into a new output directory and begins
// its persistent journal.
func CreateOutput(root string, config Config) (err error) {
	execution, err := PlanFor(config)
	if err != nil {
		return err
	}
	paths, err := validateNewRoot(root)
	if err != nil {
		return err
	}
	scripture, err := execution.Scripture()
	if err != nil {
		return err
	}
	if err = os.Mkdir(paths.Root, 0o700); err != nil {
		return err
	}
	// Failed creation leaves its partial evidence in place for inspection.
	// A retry requires a different new directory; it never erases this one.
	if err = os.Mkdir(paths.Attempts, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(paths.Config, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	if err = os.WriteFile(paths.Aion, append(scripture, '\n'), 0o600); err != nil {
		return err
	}
	if err = appendMemory(paths.Memory, InitialMemory(config)); err != nil {
		return err
	}
	host, bindings := execution.RuntimeInputs()
	aion, err := genesis.SummonRealmFile(paths.Aion, host)
	if err != nil {
		return err
	}
	stone, err := chronos.OpenPersistentAionLedger(paths.World, aion)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, stone.Release()) }()
	world, err := kernel.NewRuntimeOnStone(aion, RunID, CellSelf, bindings, stone)
	if err != nil {
		return err
	}
	if _, err = world.Begin(); err != nil {
		return err
	}
	return nil
}

// Continue advances a saved run to the budget, or saves one proposal and stops
// when pauseAt names the next moment. Resume recovers an already saved answer
// without any provider call.
func Continue(ctx context.Context, root string, resume bool, pauseAt *spec.WorldMoment, report io.Writer) (result RunResult, err error) {
	if pauseAt != nil && *pauseAt >= MomentBudget {
		return result, errors.New("sensory: pause lies outside the authored budget")
	}
	execution, paths, err := loadPlan(root)
	if err != nil {
		return result, err
	}
	if err = requireClosedFile(paths.World, "world journal"); err != nil {
		return result, err
	}
	if err = requireClosedFile(paths.Memory, "memory journal"); err != nil {
		return result, err
	}
	// Refuse path aliases and non-journals before the repository reads them.
	if err = refuseFutureAttempts(paths.Attempts, ClockEnd); err != nil {
		return result, err
	}
	host, bindings := execution.RuntimeInputs()
	aion, err := genesis.SummonRealmFile(paths.Aion, host)
	if err != nil {
		return result, err
	}
	repository, err := attemptstore.OpenAttemptRepository(paths.Attempts)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, repository.Close()) }()
	stone, err := chronos.OpenPersistentAionLedger(paths.World, aion)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, stone.Release()) }()
	world, err := kernel.ResumeRuntime(aion, RunID, CellSelf, bindings, stone)
	if err != nil {
		return result, err
	}
	if execution.Config().Body == BodyProducer {
		// A failed moment may already have committed production. Expose its
		// actual prefix and stage, never a fabricated completed receipt.
		defer func() {
			if err != nil {
				result.History = world.History()
				state, snapshotErr := execution.Facts(world)
				if snapshotErr == nil {
					result.State = state
				}
				err = errors.Join(err, snapshotErr)
			}
		}()
	}
	next, err := world.NextMoment()
	if err != nil {
		return result, err
	}
	if next >= MomentBudget {
		return result, fmt.Errorf("sensory: run already complete at moment %d", next)
	}
	if pauseAt != nil && *pauseAt < next {
		return result, fmt.Errorf("sensory: pause moment %d precedes next moment %d", *pauseAt, next)
	}
	if err = refuseFutureAttempts(paths.Attempts, next); err != nil {
		return result, err
	}
	revisions, err := loadMemory(paths.Memory)
	if err != nil {
		return result, err
	}
	if err = validateMemory(execution, repository, revisions, world.History(), next); err != nil {
		return result, err
	}
	memory := revisions[len(revisions)-1]
	if execution.Config().Body == BodyProducer {
		state, stateErr := execution.Facts(world)
		if stateErr != nil {
			return result, stateErr
		}
		if state.Producer.Cut != int64(next) {
			return result, errors.New("sensory: incomplete production interval; automatic continuation refused")
		}
		if err = state.ConservedForBody(execution.Field(), execution.Config().Body); err != nil {
			return result, err
		}
		result.Memory = memory
	}

	provider := NewPolicyOracle(execution.Config())
	request := RequestFor(next, memory)
	journal, err := repository.Journal(request.RequestID, request.PrayerID)
	if err != nil {
		return result, err
	}
	saved, exists, err := journal.Latest()
	if err != nil {
		return result, err
	}
	var attempt *resident.Attempt
	if exists {
		if !resume {
			return result, fmt.Errorf("sensory: moment %d has a saved attempt; use resume", next)
		}
		if saved.Phase != resident.PhaseProposed {
			return result, fmt.Errorf("sensory: saved moment %d phase is %s", next, saved.Phase)
		}
		if err = EqualCanonical(saved.Request, request); err != nil {
			return result, fmt.Errorf("sensory: changed saved observation or memory: %w", err)
		}
		if attempt, err = resident.Restore(world, saved, journal.Checkpoint); err != nil {
			return result, err
		}
		proposal, proposeErr := attempt.Propose(ctx, nil)
		if proposeErr != nil {
			return result, proposeErr
		}
		if proposal.Record.Answer != saved.Answer {
			return result, errors.New("sensory: restored answer changed")
		}
		result.RestoredWithoutProvider = true
	} else if resume {
		return result, fmt.Errorf("sensory: resume requires a saved proposal at moment %d", next)
	}

	for moment := next; moment < MomentBudget; moment++ {
		request = RequestFor(moment, memory)
		if journal, err = repository.Journal(request.RequestID, request.PrayerID); err != nil {
			return result, err
		}
		if moment != next || attempt == nil {
			if attempt, err = resident.New(world, request, journal.Checkpoint); err != nil {
				return result, err
			}
			if _, err = attempt.Propose(ctx, provider); err != nil {
				return result, err
			}
		}
		snapshot := attempt.Snapshot()
		if pauseAt != nil && moment == *pauseAt {
			result.ProviderCalls, result.Memory, result.History = provider.Calls(), memory, world.History()
			result.State, err = execution.Facts(world)
			if report != nil {
				_, reportErr := fmt.Fprintf(report, "saved proposal moment=%d action=%s provider_calls=%d\n",
					moment, snapshot.Answer, result.ProviderCalls)
				err = errors.Join(err, reportErr)
			}
			return result, err
		}
		sensed, err := SensedFromPercept(snapshot.Percept)
		if err != nil {
			return result, err
		}
		before, err := execution.Facts(world)
		if err != nil {
			return result, err
		}
		channel := kernel.NewSubmissionChannel(world)
		queued, submitErr := attempt.Submit(ctx, channel)
		if submitErr != nil {
			return result, submitErr
		}
		if queued.Status != resident.StatusSubmitted || queued.Record.Receipt == nil {
			return result, errors.New("sensory: submission was not durably acknowledged")
		}
		prayers := channel.Drain(moment)
		if len(prayers) != 1 {
			return result, fmt.Errorf("sensory: drained %d resident prayers", len(prayers))
		}
		if _, err = world.ProcessMoment(moment, prayers); err != nil {
			return result, err
		}
		prayer, err := ProposalPrayer(queued.Record.Proposal)
		if err != nil {
			return result, err
		}
		outcome, err := resident.OutcomeFor(world.History(), prayer)
		if err != nil {
			return result, err
		}
		after, err := execution.Facts(world)
		if err != nil {
			return result, err
		}
		if memory, err = ApplyMemory(memory, moment, queued.Record.Answer, outcome.Type, queued.Record); err != nil {
			return result, err
		}
		if err = appendMemory(paths.Memory, memory); err != nil {
			return result, err
		}
		if execution.Config().Body == BodyProducer {
			result.Memory = memory
		}
		receipt := rules.MomentReceipt(moment, sensed, queued.Record.Answer, outcome, before, after)
		result.Receipts = append(result.Receipts, receipt)
		if report != nil {
			line, marshalErr := json.Marshal(receipt)
			if marshalErr != nil {
				return result, marshalErr
			}
			if _, err := fmt.Fprintln(report, string(line)); err != nil {
				return result, err
			}
		}
		attempt = nil
	}
	result.ProviderCalls, result.Memory = provider.Calls(), memory
	result.History = world.History()
	result.State, err = execution.Facts(world)
	return result, err
}

// Verify replays the whole journal through a fresh runtime with no provider in
// reach, then reconstructs every memory revision from recorded attempts and
// committed history.
func Verify(root string) (RunResult, error) {
	var result RunResult
	execution, paths, err := loadPlan(root)
	if err != nil {
		return result, err
	}
	if err = requireClosedFile(paths.World, "world journal"); err != nil {
		return result, err
	}
	if err = requireClosedFile(paths.Memory, "memory journal"); err != nil {
		return result, err
	}
	if err = validateAttemptNames(paths.Attempts); err != nil {
		return result, err
	}
	host, bindings := execution.RuntimeInputs()
	aion, err := genesis.SummonRealmFile(paths.Aion, host)
	if err != nil {
		return result, err
	}
	repository, err := attemptstore.OpenAttemptRepository(paths.Attempts)
	if err != nil {
		return result, err
	}
	defer repository.Close()
	raised, err := chronos.RecallAionJournal(paths.World, aion)
	if err != nil {
		return result, err
	}
	defer raised.Release()
	fresh, err := kernel.NewRuntime(aion, RunID, CellSelf, bindings)
	if err != nil {
		return result, err
	}
	verification, err := raised.Verify(fresh, aion.GenesisCheckpoint())
	if err != nil {
		return result, err
	}
	if !verification.Verified() {
		return result, fmt.Errorf("sensory: replay diverged: %v", verification.Divergence)
	}
	revisions, err := loadMemory(paths.Memory)
	if err != nil {
		return result, err
	}
	if err = validateMemory(execution, repository, revisions, fresh.History(), MomentBudget); err != nil {
		return result, err
	}
	result.Memory, result.History = revisions[len(revisions)-1], fresh.History()
	if result.State, err = execution.Facts(fresh); err != nil {
		return result, err
	}
	return result, result.State.ConservedForBody(execution.Field(), execution.Config().Body)
}

// validateMemory reconstructs every memory revision from the recorded attempts
// and the committed history. A matching memory file cannot authenticate its own
// claimed input, so each historical decision input is captured again on a
// pinned, provider-free runtime before that action is executed there.
func validateMemory(execution Execution, repository *attemptstore.AttemptRepository, revisions []Memory, history []chronos.AionDecree, completed spec.WorldMoment) error {
	if len(revisions) != int(completed)+1 {
		return fmt.Errorf("sensory: memory has %d revisions for %d completed moments", len(revisions), completed)
	}
	expected := InitialMemory(execution.Config())
	if err := EqualCanonical(revisions[0], expected); err != nil {
		return fmt.Errorf("sensory: initial memory disagrees with the sealed configuration: %w", err)
	}
	scripture, err := execution.Scripture()
	if err != nil {
		return err
	}
	host, bindings := execution.RuntimeInputs()
	aion, err := genesis.SummonRealm(scripture, host)
	if err != nil {
		return err
	}
	decisionWorld, err := kernel.NewRuntime(aion, RunID, CellSelf, bindings)
	if err != nil {
		return err
	}
	if _, err = decisionWorld.Begin(); err != nil {
		return err
	}
	capture := func(uint64, resident.Record) error { return nil }
	for moment := spec.WorldMoment(0); moment < completed; moment++ {
		request := RequestFor(moment, expected)
		journal, err := repository.Journal(request.RequestID, request.PrayerID)
		if err != nil {
			return err
		}
		record, exists, err := journal.Latest()
		if err != nil {
			return err
		}
		if !exists || record.Phase != resident.PhaseSubmitted {
			return fmt.Errorf("sensory: attempt %d is missing or not submitted", moment)
		}
		if err = EqualCanonical(record.Request, request); err != nil {
			return fmt.Errorf("sensory: attempt %d changed observation or memory: %w", moment, err)
		}
		prayer, err := ProposalPrayer(record.Proposal)
		if err != nil {
			return err
		}
		outcome, err := resident.OutcomeFor(history, prayer)
		if err != nil {
			return err
		}
		prepared, err := resident.New(decisionWorld, request, capture)
		if err != nil {
			return err
		}
		if _, err = resident.Restore(decisionWorld, record, capture); err != nil {
			return fmt.Errorf("sensory: historical decision %d: %w", moment, err)
		}
		if record.InputHash != prepared.Snapshot().InputHash {
			return fmt.Errorf("sensory: historical decision %d differs from its pre-action input", moment)
		}
		if _, err = decisionWorld.ProcessMoment(moment, []spec.Prayer{prayer}); err != nil {
			return fmt.Errorf("sensory: historical decision %d cannot execute: %w", moment, err)
		}
		if expected, err = ApplyMemory(expected, moment, record.Answer, outcome.Type, record); err != nil {
			return err
		}
		if err = EqualCanonical(revisions[int(moment)+1], expected); err != nil {
			return fmt.Errorf("sensory: memory after moment %d disagrees with authorized history: %w", moment, err)
		}
	}
	return nil
}

func appendMemory(path string, memory Memory) error {
	memory.Version = memoryVersion
	raw, err := json.Marshal(memory)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	written, writeErr := file.Write(append(raw, '\n'))
	syncErr, closeErr := file.Sync(), file.Close()
	if writeErr == nil && written != len(raw)+1 {
		writeErr = io.ErrShortWrite
	}
	return errors.Join(writeErr, syncErr, closeErr)
}

func loadMemory(path string) ([]Memory, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, errors.New("sensory: memory journal is empty")
	}
	if raw[len(raw)-1] != '\n' {
		return nil, errors.New("sensory: memory journal has a torn final line")
	}
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 1024), 1<<20)
	var revisions []Memory
	line := 0
	for scanner.Scan() {
		line++
		var memory Memory
		decoder := json.NewDecoder(bytes.NewReader(scanner.Bytes()))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&memory); err != nil {
			return nil, fmt.Errorf("sensory: memory line %d: %w", line, err)
		}
		var extra any
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
			if err == nil {
				err = errors.New("multiple JSON values")
			}
			return nil, fmt.Errorf("sensory: memory line %d: %w", line, err)
		}
		if memory.Version != memoryVersion || len(memory.Actions) != line-1 {
			return nil, fmt.Errorf("sensory: memory line %d has a discontinuous revision", line)
		}
		revisions = append(revisions, memory)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return revisions, nil
}

// loadPlan reads the sealed configuration and refuses an aion whose bytes are
// not exactly what that configuration produces.
func loadPlan(root string) (Execution, Paths, error) {
	paths, err := validateExistingRoot(root)
	if err != nil {
		return Execution{}, Paths{}, err
	}
	config, err := loadConfig(paths.Config)
	if err != nil {
		return Execution{}, Paths{}, err
	}
	execution, err := PlanFor(config)
	if err != nil {
		return Execution{}, Paths{}, err
	}
	expected, err := execution.Scripture()
	if err != nil {
		return Execution{}, Paths{}, err
	}
	actual, err := os.ReadFile(paths.Aion)
	if err != nil {
		return Execution{}, Paths{}, err
	}
	if !bytes.Equal(actual, append(expected, '\n')) {
		return Execution{}, Paths{}, errors.New("sensory: aion bytes differ from the sealed configuration")
	}
	return execution, paths, nil
}

func loadConfig(path string) (Config, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return Config{}, fmt.Errorf("sensory: sealed configuration: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return Config{}, errors.New("sensory: sealed configuration is an unsafe path alias")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		return Config{}, errors.New("sensory: sealed configuration is empty or torn")
	}
	var config Config
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return Config{}, fmt.Errorf("sensory: sealed configuration: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			err = errors.New("multiple JSON values")
		}
		return Config{}, fmt.Errorf("sensory: sealed configuration: %w", err)
	}
	if err := config.Sealed(); err != nil {
		return Config{}, err
	}
	return config, nil
}

func requireClosedFile(path, label string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("sensory: %s: %w", label, err)
	}
	if len(raw) == 0 {
		return fmt.Errorf("sensory: %s is empty", label)
	}
	if raw[len(raw)-1] != '\n' {
		return fmt.Errorf("sensory: %s has a torn final line", label)
	}
	return nil
}

func validateNewRoot(root string) (Paths, error) {
	if strings.TrimSpace(root) == "" {
		return Paths{}, errors.New("sensory: output directory is empty")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return Paths{}, err
	}
	if _, err = os.Lstat(abs); err == nil {
		return Paths{}, fmt.Errorf("sensory: output directory already exists: %s", abs)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Paths{}, err
	}
	parent := filepath.Dir(abs)
	info, err := os.Stat(parent)
	if err != nil || !info.IsDir() {
		return Paths{}, errors.New("sensory: output parent must be an existing directory")
	}
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return Paths{}, err
	}
	if !samePath(parent, resolved) {
		return Paths{}, errors.New("sensory: output parent is an unsafe path alias")
	}
	return OutputPaths(abs), nil
}

func validateExistingRoot(root string) (Paths, error) {
	if strings.TrimSpace(root) == "" {
		return Paths{}, errors.New("sensory: output directory is empty")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return Paths{}, err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return Paths{}, err
	}
	if !samePath(abs, resolved) {
		return Paths{}, errors.New("sensory: output directory is an unsafe path alias")
	}
	paths := OutputPaths(abs)
	for _, path := range []string{paths.Aion, paths.World, paths.Attempts, paths.Memory, paths.Config} {
		info, err := os.Lstat(path)
		if err != nil {
			return Paths{}, fmt.Errorf("sensory: missing fixed input %s: %w", filepath.Base(path), err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return Paths{}, fmt.Errorf("sensory: fixed input %s is an unsafe path alias", filepath.Base(path))
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || !samePath(path, resolved) {
			return Paths{}, fmt.Errorf("sensory: fixed input %s is an unsafe path alias", filepath.Base(path))
		}
	}
	return paths, nil
}

func samePath(left, right string) bool {
	left, right = filepath.Clean(left), filepath.Clean(right)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

func validateAttemptNames(directory string) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	allowed := map[string]bool{}
	for moment := 0; moment < MomentBudget; moment++ {
		allowed[attemptName(moment)] = true
	}
	count := 0
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("sensory: attempt journal %s is an unsafe path alias", entry.Name())
		}
		if entry.IsDir() {
			return fmt.Errorf("sensory: unexpected attempt directory %s", entry.Name())
		}
		if entry.Name() == ".resident-attempts.lock" {
			return errors.New("sensory: stale attempt lock")
		}
		if !allowed[entry.Name()] {
			return fmt.Errorf("sensory: conflicting attempt journal %s", entry.Name())
		}
		count++
	}
	if count == 0 {
		return errors.New("sensory: attempt journals are missing")
	}
	if count != MomentBudget {
		return fmt.Errorf("sensory: incomplete attempt set has %d of %d journals", count, MomentBudget)
	}
	return nil
}

func refuseFutureAttempts(directory string, next spec.WorldMoment) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	const prefix, suffix = "cell-", ".jsonl"
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("sensory: attempt journal %s is an unsafe path alias", entry.Name())
		}
		name := entry.Name()
		if entry.IsDir() {
			return fmt.Errorf("sensory: unexpected attempt directory %s", name)
		}
		if name == ".resident-attempts.lock" {
			continue
		}
		if len(name) != len(prefix)+3+len(suffix) || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
			return fmt.Errorf("sensory: conflicting attempt journal %s", name)
		}
		moment, err := strconv.Atoi(name[len(prefix) : len(prefix)+3])
		if err != nil || moment < 0 || name != attemptName(moment) {
			return fmt.Errorf("sensory: conflicting attempt journal %s", name)
		}
		if spec.WorldMoment(moment) > next {
			return fmt.Errorf("sensory: future attempt %s conflicts with next moment %d", name, next)
		}
	}
	return nil
}

func attemptName(moment int) string { return fmt.Sprintf("cell-%03d.jsonl", moment) }
