package catchment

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
	attemptstore "github.com/origin-realm/origin/nous/resident/attemptstore"
	"github.com/origin-realm/origin/proto/spec"
	rules "github.com/origin-realm/origin/worldpack/catchment"
)

const memoryVersion = rules.MemoryVersion

type Paths struct{ Root, Aion, World, Attempts, Memory string }

func OutputPaths(root string) Paths {
	return Paths{root, filepath.Join(root, "aion.json"), filepath.Join(root, "world.jsonl"), filepath.Join(root, "attempts"), filepath.Join(root, "memory.jsonl")}
}

func CreateOutput(root string) (err error) {
	plan, err := rules.DefaultPlan(legacyRain)
	if err != nil {
		return err
	}
	return createOutput(root, plan)
}

func CreateExperimentOutput(root string, config ExperimentConfig) error {
	plan, err := rules.ExperimentPlan(config)
	if err != nil {
		return err
	}
	return createOutput(root, plan)
}

func createOutput(root string, plan rules.Plan) (err error) {
	paths, err := validateNewRoot(root)
	if err != nil {
		return err
	}
	scripture, err := plan.Scripture()
	if err != nil {
		return err
	}
	if err = os.Mkdir(paths.Root, 0o700); err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(paths.Root)
		}
	}()
	if err = os.Mkdir(paths.Attempts, 0o700); err != nil {
		return err
	}
	if config := plan.Config(); config != nil {
		if err = writeExperimentConfig(paths.Root, *config); err != nil {
			return err
		}
	}
	if err = os.WriteFile(paths.Aion, append(scripture, '\n'), 0o600); err != nil {
		return err
	}
	if err = appendMemory(paths.Memory, plan.InitialMemory()); err != nil {
		return err
	}
	aion, err := genesis.SummonRealmFile(paths.Aion, plan.Host)
	if err != nil {
		return err
	}
	stone, err := chronos.OpenPersistentAionLedger(paths.World, aion)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, stone.Release()) }()
	world, err := kernel.NewRuntimeOnStone(aion, plan.RunID, KeeperSelf, plan.Bindings, stone)
	if err != nil {
		return err
	}
	if _, err = world.Begin(); err != nil {
		return err
	}
	cleanup = false
	return nil
}

type Receipt = rules.Receipt
type RunResult = rules.RunResult

func Continue(ctx context.Context, root string, resume bool, pauseAt *spec.WorldMoment, report io.Writer) (result RunResult, err error) {
	plan, err := rules.DefaultPlan(legacyRain)
	if err != nil {
		return result, err
	}
	return continueWithPlan(ctx, root, resume, pauseAt, report, plan)
}

func ContinueExperiment(ctx context.Context, root string, resume bool, pauseAt *spec.WorldMoment, report io.Writer) (result RunResult, err error) {
	plan, err := loadExperimentPlan(root)
	if err != nil {
		return result, err
	}
	return continueWithPlan(ctx, root, resume, pauseAt, report, plan)
}

// ExperimentPrefix runs the authored experiment without writing a journal.
func ExperimentPrefix(ctx context.Context, config ExperimentConfig, moments int) (RunResult, error) {
	return rules.ExperimentPrefix(ctx, config, moments)
}

func continueWithPlan(ctx context.Context, root string, resume bool, pauseAt *spec.WorldMoment, report io.Writer, plan rules.Plan) (result RunResult, err error) {
	return continueTo(ctx, root, resume, pauseAt, report, plan, MomentBudget, nil)
}

func continueTo(ctx context.Context, root string, resume bool, pauseAt *spec.WorldMoment, report io.Writer, plan rules.Plan, end spec.WorldMoment, source *sourceTurn) (result RunResult, err error) {
	paths, err := validateExistingRoot(root)
	if err != nil {
		return result, err
	}
	if err = requireClosedFile(paths.World, "world journal"); err != nil {
		return result, err
	}
	if err = requireClosedFile(paths.Memory, "memory journal"); err != nil {
		return result, err
	}
	aion, err := genesis.SummonRealmFile(paths.Aion, plan.Host)
	if err != nil {
		return result, err
	}
	repository, err := attemptstore.OpenAttemptRepository(paths.Attempts)
	if err != nil {
		return result, err
	}
	// Reports describe durable work. Keep the first write failure without
	// interrupting the run before its requested pause or endpoint.
	var reportErr error
	defer func() { err = errors.Join(err, repository.Close(), reportErr) }()
	stone, err := chronos.OpenPersistentAionLedger(paths.World, aion)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, stone.Release()) }()
	world, err := kernel.ResumeRuntime(aion, plan.RunID, KeeperSelf, plan.Bindings, stone)
	if err != nil {
		return result, err
	}
	next, err := world.NextMoment()
	if err != nil {
		return result, err
	}
	if next >= MomentBudget {
		return result, fmt.Errorf("catchment: run already complete at moment %d", next)
	}
	if source != nil && next != end-1 {
		return result, fmt.Errorf("catchment: expected the untouched moment %d, found %d", end-1, next)
	}
	if next >= end {
		return result, fmt.Errorf("catchment: exclusive endpoint %d does not follow next moment %d", end, next)
	}
	if pauseAt != nil && *pauseAt < next {
		return result, fmt.Errorf("catchment: pause moment %d precedes next moment %d", *pauseAt, next)
	}
	if err = validateNoFutureAttempts(paths.Attempts, next); err != nil {
		return result, err
	}
	revisions, err := loadMemory(paths.Memory)
	if err != nil {
		return result, err
	}
	bindings, err := readSourceBindings(paths.Root, next)
	if err != nil {
		return result, err
	}
	if err = validateMemoryWithPlan(repository, revisions, world.History(), next, plan, bindings); err != nil {
		return result, err
	}
	memory := revisions[len(revisions)-1]
	request := plan.Request(next, memory)
	journal, err := repository.Journal(request.RequestID, request.PrayerID)
	if err != nil {
		return result, err
	}
	saved, exists, err := journal.Latest()
	if err != nil {
		return result, err
	}
	if source != nil && exists {
		return result, refuseSourceChange(saved)
	}
	if source != nil {
		if err := source.checkCut(world.History(), memory); err != nil {
			return result, err
		}
	}
	provider := plan.Provider()
	var attempt *resident.Attempt
	if exists {
		if !resume {
			return result, fmt.Errorf("catchment: moment %d has a saved attempt; use resume", next)
		}
		if saved.Phase != resident.PhaseProposed {
			return result, fmt.Errorf("catchment: saved moment %d phase is %s", next, saved.Phase)
		}
		if err = EqualCanonical(saved.Request, request); err != nil {
			return result, fmt.Errorf("catchment: changed saved observation or memory: %w", err)
		}
		binding, present, err := readSourceBinding(paths.Root, next)
		if err != nil {
			return result, err
		}
		if present {
			prepared, err := resident.New(world, request, func(uint64, resident.Record) error { return nil })
			if err != nil {
				return result, err
			}
			if err := binding.verify(prepared, world.History(), memory); err != nil {
				return result, err
			}
		}
		attempt, err = resident.Restore(world, saved, journal.Checkpoint)
		if err != nil {
			return result, err
		}
		proposal, proposeErr := attempt.Propose(ctx, nil)
		if proposeErr != nil {
			return result, proposeErr
		}
		if proposal.Record.Answer != saved.Answer {
			return result, errors.New("catchment: restored answer changed")
		}
		result.RestoredWithoutProvider = true
	} else if resume {
		return result, fmt.Errorf("catchment: resume requires a saved proposal at moment %d", next)
	}
	for moment := next; moment < end; moment++ {
		request = plan.Request(moment, memory)
		journal, err = repository.Journal(request.RequestID, request.PrayerID)
		if err != nil {
			return result, err
		}
		if moment != next || attempt == nil {
			if err := requireUnusedSource(paths.Root, moment); err != nil {
				return result, err
			}
			attempt, err = resident.New(world, request, journal.Checkpoint)
			if err != nil {
				return result, err
			}
			if source != nil {
				if err = source.propose(ctx, paths.Root, attempt); err != nil {
					return result, err
				}
			} else if _, err = attempt.Propose(ctx, provider); err != nil {
				return result, err
			}
		}
		snapshot := attempt.Snapshot()
		if pauseAt != nil && moment == *pauseAt {
			result.ProviderCalls, result.Memory, result.History = provider.Calls(), memory, world.History()
			result.State, err = Facts(world)
			if report != nil {
				_, writeErr := fmt.Fprintf(report, "saved proposal moment=%d action=%s provider_calls=%d\n",
					moment, snapshot.Answer, result.ProviderCalls)
				if writeErr != nil && reportErr == nil {
					reportErr = fmt.Errorf("write saved proposal report: %w", writeErr)
				}
			}
			if reportErr != nil {
				command := "resume"
				if plan.Config() != nil {
					command = "experiment-resume"
				}
				reportErr = fmt.Errorf("catchment: saved proposal at moment %d; use %s with the same output directory instead of proposing again: %w",
					moment, command, reportErr)
			}
			return result, err
		}
		receipt, nextMemory, err := plan.CommitAttempt(ctx, world, attempt, memory, moment)
		if err != nil {
			return result, err
		}
		memory = nextMemory
		if err = appendMemory(paths.Memory, memory); err != nil {
			return result, err
		}
		result.Receipts = append(result.Receipts, receipt)
		if report != nil {
			raw, _ := json.Marshal(receipt)
			if _, writeErr := fmt.Fprintln(report, string(raw)); writeErr != nil && reportErr == nil {
				reportErr = fmt.Errorf("write receipt for committed moment %d: %w", moment, writeErr)
			}
		}
		attempt = nil
	}
	result.ProviderCalls, result.Memory = provider.Calls(), memory
	if source != nil {
		result.ProviderCalls = 1
	}
	result.State, err = Facts(world)
	result.History = world.History()
	if reportErr != nil && err == nil {
		command := "verify"
		if end < MomentBudget {
			command = fmt.Sprintf("verify -at %d", end)
		} else if plan.Config() != nil {
			command = "experiment-verify"
		}
		reportErr = fmt.Errorf("catchment: history has %d committed moments; use %s with the same output directory instead of rerunning: %w",
			end, command, reportErr)
	}
	return result, err
}

func Verify(root string) (RunResult, error) {
	plan, err := rules.DefaultPlan(legacyRain)
	if err != nil {
		return RunResult{}, err
	}
	return verifyWithPlan(root, plan)
}

func VerifyExperiment(root string) (RunResult, error) {
	plan, err := loadExperimentPlan(root)
	if err != nil {
		return RunResult{}, err
	}
	return verifyWithPlan(root, plan)
}

func verifyWithPlan(root string, plan rules.Plan) (RunResult, error) {
	result, err := verifyThrough(root, plan, nil)
	return result.RunResult, err
}

func verifyThrough(root string, plan rules.Plan, cut *spec.WorldMoment) (VerifiedCut, error) {
	var result VerifiedCut
	completed := spec.WorldMoment(MomentBudget)
	if cut != nil {
		completed = *cut
	}
	paths, err := validateExistingRoot(root)
	if err != nil {
		return result, err
	}
	if err = requireClosedFile(paths.World, "world journal"); err != nil {
		return result, err
	}
	if err = requireClosedFile(paths.Memory, "memory journal"); err != nil {
		return result, err
	}
	if completed == MomentBudget {
		err = validateAttemptNames(paths.Attempts)
	} else {
		err = validateNoFutureAttempts(paths.Attempts, completed)
	}
	if err != nil {
		return result, err
	}
	aion, err := genesis.SummonRealmFile(paths.Aion, plan.Host)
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
	fresh, err := kernel.NewRuntime(aion, plan.RunID, KeeperSelf, plan.Bindings)
	if err != nil {
		return result, err
	}
	verification, err := raised.Verify(fresh, aion.GenesisCheckpoint())
	if err != nil {
		return result, err
	}
	if !verification.Verified() {
		return result, fmt.Errorf("catchment: replay diverged: %v", verification.Divergence)
	}
	revisions, err := loadMemory(paths.Memory)
	if err != nil {
		return result, err
	}
	history := fresh.History()
	if cut != nil && (len(history) == 0 || completed == 0 && len(history) != 1 ||
		completed > 0 && history[len(history)-1].Event.WorldTime != completed-1) {
		return result, fmt.Errorf("catchment: verified world does not end at the requested cut %d", completed)
	}
	bindings, err := readSourceBindings(paths.Root, completed)
	if err != nil {
		return result, err
	}
	if err = validateMemoryWithPlan(repository, revisions, history, completed, plan, bindings); err != nil {
		return result, err
	}
	if cut != nil && completed < MomentBudget {
		request := plan.Request(completed, revisions[len(revisions)-1])
		journal, err := repository.Journal(request.RequestID, request.PrayerID)
		if err != nil {
			return result, err
		}
		if saved, exists, err := journal.Latest(); err != nil {
			return result, err
		} else if exists {
			return result, refuseSourceChange(saved)
		}
		if err := requireUnusedSource(paths.Root, completed); err != nil {
			return result, err
		}
	}
	result.Memory, result.History = revisions[len(revisions)-1], history
	result.SourceBindings = len(bindings)
	result.State, err = Facts(fresh)
	return result, err
}

func validateMemoryWithPlan(repository *attemptstore.AttemptRepository, revisions []Memory, history []chronos.AionDecree, completed spec.WorldMoment, plan rules.Plan, bindings map[spec.WorldMoment]sourceBinding) error {
	if len(revisions) != int(completed)+1 {
		return fmt.Errorf("catchment: memory has %d revisions for %d completed moments", len(revisions), completed)
	}
	expected := plan.InitialMemory()
	if err := EqualCanonical(revisions[0], expected); err != nil {
		return fmt.Errorf("catchment: initial memory disagrees with authorized history: %w", err)
	}
	var decisionWorld *kernel.Runtime
	if plan.Config() != nil || len(bindings) != 0 {
		raw, err := plan.Scripture()
		if err != nil {
			return err
		}
		aion, err := genesis.SummonRealm(raw, plan.Host)
		if err != nil {
			return err
		}
		decisionWorld, err = kernel.NewRuntime(aion, plan.RunID, KeeperSelf, plan.Bindings)
		if err != nil {
			return err
		}
		if _, err := decisionWorld.Begin(); err != nil {
			return err
		}
	}
	for moment := spec.WorldMoment(0); moment < completed; moment++ {
		request := plan.Request(moment, expected)
		journal, err := repository.Journal(request.RequestID, request.PrayerID)
		if err != nil {
			return err
		}
		record, exists, err := journal.Latest()
		if err != nil {
			return err
		}
		if !exists || record.Phase != resident.PhaseSubmitted {
			return fmt.Errorf("catchment: attempt %d is missing or not submitted", moment)
		}
		if err = EqualCanonical(record.Request, request); err != nil {
			return fmt.Errorf("catchment: attempt %d changed observation or memory: %w", moment, err)
		}
		prayer, err := ProposalPrayer(record.Proposal)
		if err != nil {
			return err
		}
		outcome, err := resident.OutcomeFor(history, prayer)
		if err != nil {
			return err
		}
		if decisionWorld != nil {
			// A matching memory file cannot authenticate its own claimed input.
			// Capture again before this action on the pinned, provider-free history.
			capture := func(uint64, resident.Record) error { return nil }
			prepared, err := resident.New(decisionWorld, request, capture)
			if err != nil {
				return err
			}
			if _, err := resident.Restore(decisionWorld, record, capture); err != nil {
				return fmt.Errorf("catchment: historical decision %d: %w", moment, err)
			}
			if record.InputHash != prepared.Snapshot().InputHash {
				return fmt.Errorf("catchment: historical decision %d differs from its pre-action input", moment)
			}
			if binding, ok := bindings[moment]; ok {
				if err := binding.verify(prepared, decisionWorld.History(), expected); err != nil {
					return fmt.Errorf("catchment: source binding for moment %d: %w", moment, err)
				}
			}
			if _, err := decisionWorld.ProcessMoment(moment, []spec.Prayer{prayer}); err != nil {
				return fmt.Errorf("catchment: historical decision %d cannot execute: %w", moment, err)
			}
		}
		expected, err = plan.ApplyMemory(expected, moment, record.Answer, outcome.Type, record, history)
		if err != nil {
			return err
		}
		if err := EqualCanonical(revisions[int(moment)+1], expected); err != nil {
			return fmt.Errorf("catchment: memory after moment %d disagrees with authorized history: %w", moment, err)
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
		return nil, errors.New("catchment: memory journal is empty")
	}
	if raw[len(raw)-1] != '\n' {
		return nil, errors.New("catchment: memory journal has a torn final line")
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
			return nil, fmt.Errorf("catchment: memory line %d: %w", line, err)
		}
		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			if err == nil {
				err = errors.New("multiple JSON values")
			}
			return nil, fmt.Errorf("catchment: memory line %d: %w", line, err)
		}
		if memory.Version != memoryVersion || len(memory.Actions) != line-1 {
			return nil, fmt.Errorf("catchment: memory line %d has discontinuous revision", line)
		}
		revisions = append(revisions, memory)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return revisions, nil
}

func requireClosedFile(path, label string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("catchment: %s: %w", label, err)
	}
	if len(raw) == 0 {
		return fmt.Errorf("catchment: %s is empty", label)
	}
	if raw[len(raw)-1] != '\n' {
		return fmt.Errorf("catchment: %s has a torn final line", label)
	}
	return nil
}
func loadExperimentPlan(root string) (rules.Plan, error) {
	paths, err := validateExistingRoot(root)
	if err != nil {
		return rules.Plan{}, err
	}
	config, err := loadExperimentConfig(paths.Root)
	if err != nil {
		return rules.Plan{}, err
	}
	plan, err := rules.ExperimentPlan(config)
	if err != nil {
		return rules.Plan{}, err
	}
	expected, err := plan.Scripture()
	if err != nil {
		return rules.Plan{}, err
	}
	actual, err := os.ReadFile(paths.Aion)
	if err != nil {
		return rules.Plan{}, err
	}
	if !bytes.Equal(actual, append(expected, '\n')) {
		return rules.Plan{}, errors.New("catchment: experiment Aion differs from sealed config")
	}
	return plan, nil
}

func summon(path string) (*genesis.SummonedRealm, error) {
	host, err := HostRegistry()
	if err != nil {
		return nil, err
	}
	return genesis.SummonRealmFile(path, host)
}

func validateNewRoot(root string) (Paths, error) {
	if strings.TrimSpace(root) == "" {
		return Paths{}, errors.New("catchment: output directory is empty")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return Paths{}, err
	}
	if _, err = os.Lstat(abs); err == nil {
		return Paths{}, fmt.Errorf("catchment: output directory already exists: %s", abs)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Paths{}, err
	}
	parent := filepath.Dir(abs)
	info, err := os.Stat(parent)
	if err != nil || !info.IsDir() {
		return Paths{}, errors.New("catchment: output parent must be an existing directory")
	}
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return Paths{}, err
	}
	if !samePath(parent, resolved) {
		return Paths{}, errors.New("catchment: output parent is an unsafe path alias")
	}
	return OutputPaths(abs), nil
}
func validateExistingRoot(root string) (Paths, error) {
	if strings.TrimSpace(root) == "" {
		return Paths{}, errors.New("catchment: output directory is empty")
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
		return Paths{}, errors.New("catchment: output directory is an unsafe path alias")
	}
	paths := OutputPaths(abs)
	for _, path := range []string{paths.Aion, paths.World, paths.Attempts, paths.Memory} {
		info, err := os.Lstat(path)
		if err != nil {
			return Paths{}, fmt.Errorf("catchment: missing fixed input %s: %w", filepath.Base(path), err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return Paths{}, fmt.Errorf("catchment: fixed input %s is an unsafe path alias", filepath.Base(path))
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || !samePath(path, resolved) {
			return Paths{}, fmt.Errorf("catchment: fixed input %s is an unsafe path alias", filepath.Base(path))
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
		allowed[fmt.Sprintf("catchment-%03d.jsonl", moment)] = true
	}
	count := 0
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("catchment: attempt journal %s is an unsafe path alias", entry.Name())
		}
		if entry.IsDir() {
			return fmt.Errorf("catchment: unexpected attempt directory %s", entry.Name())
		}
		if entry.Name() == ".resident-attempts.lock" {
			return errors.New("catchment: stale attempt lock")
		}
		if !allowed[entry.Name()] {
			return fmt.Errorf("catchment: conflicting attempt journal %s", entry.Name())
		}
		count++
	}
	if count == 0 {
		return errors.New("catchment: attempt journals are missing")
	}
	if count != MomentBudget {
		return fmt.Errorf("catchment: incomplete attempt set has %d of %d journals", count, MomentBudget)
	}
	return nil
}

func validateNoFutureAttempts(directory string, next spec.WorldMoment) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("catchment: attempt journal %s is an unsafe path alias", entry.Name())
		}
		if entry.Name() == ".resident-attempts.lock" {
			continue
		}
		const prefix, suffix = "catchment-", ".jsonl"
		name := entry.Name()
		if len(name) != len(prefix)+3+len(suffix) || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
			return fmt.Errorf("catchment: conflicting attempt journal %s", entry.Name())
		}
		moment, err := strconv.Atoi(name[len(prefix) : len(prefix)+3])
		if err != nil {
			return fmt.Errorf("catchment: conflicting attempt journal %s", entry.Name())
		}
		if spec.WorldMoment(moment) > next {
			return fmt.Errorf("catchment: future attempt %s conflicts with next moment %d", entry.Name(), next)
		}
	}
	return nil
}
