// Command cistern runs one model-resident attempt journal across clean process
// boundaries. It never starts a provider server or chooses an endpoint/key.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"

	cistern "github.com/origin-realm/origin/hosts/cistern"
)

const usageProse = `usage: cistern <mode> [flags]

  author     write aion.json and host-roster.json
  prepare    begin the world and save moment 0's proposal without submission
  continue   reopen the next saved proposal; optionally pause at a later moment
  verify     verification-replay the journal in a fresh runtime with provider routing disabled
  why        verification-replay the journal and explain one recorded denial
  observe    verification-replay a delivery, keeper page, or saved handoff
  view       verify a journal and publish a bounded, read-only local view
  control    run the same six scripted choices uninterrupted in memory

why takes -event naming a recorded denial by event id or prayer identity. It
answers from the replayed stone only; it never calls a provider.
view requires -event, -trusted-operator and an explicit new -out file. It
verifies the journal once and publishes a bounded local read-only snapshot.

For one delivery, observe requires -delivery (exact event id), -self and -trusted-operator.
Use -delivery-page with -trusted-operator to page through the authored keeper's
deliveries. Page-only flags are -limit, -max-bytes and -after (the previous next JSON).
It reports the recorded ObservationDelivery, not a decision input, current recall
permission or evidence of learning. -trusted-operator attests local historical
access, not authentication. A verified finite prefix is queryable. No provider
is constructed; the journal is released before publishing an answer.
Use -handoff -attempts with -trusted-operator to inspect a quiescent run's
next saved proposal without becoming its writer or reserving a handoff.

prepare and continue default to a deterministic fake provider. To call a
caller-managed OpenAI-compatible service, explicitly set -provider openai,
-endpoint, -model, and -key-env. This program never starts a server.

`

type options struct {
	aion            string
	journal         string
	attempts        string
	event           string
	delivery        string
	self            string
	trustedOperator bool
	deliveryPage    bool
	handoff         bool
	boundedView     bool
	pageLimit       int
	pageBytes       int
	afterDelivery   resident.JournalDeliveryCursor
	out             string
	provider        string
	endpoint        string
	model           string
	keyEnv          string
	timeout         time.Duration
	pauseAt         *spec.WorldMoment
	context         context.Context
	report          io.Writer
	providerFn      func([]string) (*countedOracle, error)
}

func main() {
	if code := run(os.Args[1:], os.Stdout, os.Stderr); code != 0 {
		os.Exit(code)
	}
}

func run(arguments []string, report, lament io.Writer) int {
	if len(arguments) == 0 {
		fmt.Fprint(lament, usageProse)
		return 2
	}
	mode := arguments[0]
	gate := flag.NewFlagSet("cistern "+mode, flag.ContinueOnError)
	gate.SetOutput(lament)
	configuration := options{context: context.Background(), report: report}
	gate.StringVar(&configuration.aion, "aion", "aion.json", "authored realm document")
	gate.StringVar(&configuration.journal, "journal", "", "authoritative world journal")
	gate.StringVar(&configuration.attempts, "attempts", "", "attempt checkpoint directory")
	gate.StringVar(&configuration.event, "event", "", "recorded denial to explain: an event id or a prayer id")
	gate.StringVar(&configuration.delivery, "delivery", "", "observe only: exact delivery event id, not a prayer id or moment")
	gate.StringVar(&configuration.self, "self", "", "observe only: recipient SelfID recorded in that delivery")
	gate.BoolVar(&configuration.trustedOperator, "trusted-operator", false, "observe or view: attest local historical access (not authentication)")
	gate.BoolVar(&configuration.deliveryPage, "delivery-page", false, "observe only: read a bounded page for the authored keeper")
	gate.BoolVar(&configuration.handoff, "handoff", false, "observe only: inspect a quiescent run's saved next proposal")
	gate.IntVar(&configuration.pageLimit, "limit", 16, "delivery page maximum count (1 through 256)")
	gate.IntVar(&configuration.pageBytes, "max-bytes", maxObservePageBytes, "delivery page maximum canonical delivery bytes")
	after := gate.String("after", "", "delivery page cursor as the exact next JSON object from a previous page")
	gate.StringVar(&configuration.out, "out", ".", "author output directory or new view file")
	gate.StringVar(&configuration.provider, "provider", "scripted", "scripted or openai")
	gate.StringVar(&configuration.endpoint, "endpoint", "", "caller-selected OpenAI-compatible chat completions endpoint")
	gate.StringVar(&configuration.model, "model", "", "caller-selected provider model")
	gate.StringVar(&configuration.keyEnv, "key-env", "", "caller-selected environment variable holding the provider key")
	gate.DurationVar(&configuration.timeout, "timeout", 60*time.Second, "whole command provider deadline")
	gate.Func("pause-at", "continue through earlier moments, then save this moment without submission", func(value string) error {
		parsed, err := strconv.ParseUint(value, 10, 64)
		if err != nil {
			return fmt.Errorf("invalid world moment %q: %w", value, err)
		}
		moment := spec.WorldMoment(parsed)
		configuration.pauseAt = &moment
		return nil
	})
	if err := gate.Parse(arguments[1:]); err != nil {
		return 2
	}
	if gate.NArg() != 0 {
		fmt.Fprintf(lament, "cistern %s: unexpected positional arguments: %q\n", mode, gate.Args())
		return 2
	}
	if configuration.timeout <= 0 {
		fmt.Fprintln(lament, "cistern: -timeout must be positive")
		return 2
	}
	if configuration.pauseAt != nil {
		if mode != "continue" {
			fmt.Fprintf(lament, "cistern %s: -pause-at is only valid with continue\n", mode)
			return 2
		}
		if *configuration.pauseAt >= cistern.MomentBudget {
			fmt.Fprintf(lament, "cistern continue: -pause-at must lie in moments 0..%d\n", cistern.ClockEnd)
			return 2
		}
	}
	if configuration.event != "" && mode != "why" && mode != "view" {
		fmt.Fprintf(lament, "cistern %s: -event is only valid with why or view\n", mode)
		return 2
	}
	if (mode == "why" || mode == "view") && configuration.event == "" {
		fmt.Fprintf(lament, "cistern %s: -event is required\n", mode)
		return 2
	}
	used := make(map[string]bool)
	gate.Visit(func(argument *flag.Flag) { used[argument.Name] = true })
	if mode == "view" {
		if !configuration.trustedOperator {
			fmt.Fprintln(lament, "cistern view: -trusted-operator is required")
			return 2
		}
		if !used["out"] || strings.TrimSpace(configuration.out) == "" {
			fmt.Fprintln(lament, "cistern view: an explicit new -out file is required")
			return 2
		}
		for name := range used {
			switch name {
			case "aion", "journal", "event", "trusted-operator", "out":
			default:
				fmt.Fprintf(lament, "cistern view: -%s is not supported\n", name)
				return 2
			}
		}
	} else if mode == "observe" && configuration.handoff {
		for name := range used {
			switch name {
			case "aion", "journal", "attempts", "trusted-operator", "handoff":
			default:
				fmt.Fprintf(lament, "cistern observe -handoff: -%s is not supported\n", name)
				return 2
			}
		}
		if err := checkObserveArguments(configuration); err != nil {
			fmt.Fprintf(lament, "cistern: %v\n", err)
			return 2
		}
	} else if mode == "observe" {
		if used["event"] {
			fmt.Fprintln(lament, "cistern observe: use -delivery, not -event")
			return 2
		}
		if configuration.deliveryPage && (used["delivery"] || used["self"]) {
			fmt.Fprintln(lament, "cistern observe: -delivery-page cannot be combined with -delivery or -self")
			return 2
		}
		if !configuration.deliveryPage && (used["after"] || used["limit"] || used["max-bytes"]) {
			fmt.Fprintln(lament, "cistern observe: -after, -limit and -max-bytes require -delivery-page")
			return 2
		}
		if err := checkObserveArguments(configuration); err != nil {
			fmt.Fprintf(lament, "cistern: %v\n", err)
			return 2
		}
		if used["after"] {
			cursor, err := parseObserveCursor(*after)
			if err != nil {
				fmt.Fprintf(lament, "cistern observe: %v\n", err)
				return 2
			}
			configuration.afterDelivery = cursor
		}
	} else {
		for _, name := range []string{"delivery", "self", "trusted-operator", "delivery-page", "handoff", "after", "limit", "max-bytes"} {
			if used[name] {
				fmt.Fprintf(lament, "cistern %s: -%s is only valid with observe\n", mode, name)
				return 2
			}
		}
	}
	configuration.providerFn = func(script []string) (*countedOracle, error) {
		return configuredProvider(configuration, script)
	}

	var err error
	switch mode {
	case "author":
		err = author(configuration.out, report)
	case "prepare":
		err = prepare(configuration)
	case "continue":
		err = continueWorld(configuration)
	case "verify":
		err = verify(configuration)
	case "why":
		err = why(configuration)
	case "observe":
		err = observe(configuration)
	case "view":
		err = view(configuration)
	case "control":
		err = control(configuration)
	default:
		fmt.Fprintf(lament, "cistern: unknown mode %q\n\n%s", mode, usageProse)
		return 2
	}
	if err != nil {
		fmt.Fprintf(lament, "cistern %s: %v\n", mode, err)
		return 1
	}
	return 0
}

func author(directory string, report io.Writer) error {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	scripture, err := cistern.Scripture(cistern.Realm())
	if err != nil {
		return err
	}
	roster, err := cistern.HostRoster()
	if err != nil {
		return err
	}
	for _, document := range []struct {
		name string
		raw  []byte
	}{{"aion.json", scripture}, {"host-roster.json", roster}} {
		path := filepath.Join(directory, document.name)
		if err := os.WriteFile(path, append(document.raw, '\n'), 0o600); err != nil {
			return err
		}
		fmt.Fprintf(report, "wrote %s\n", path)
	}
	return nil
}

func prepare(configuration options) (err error) {
	if configuration.journal == "" || configuration.attempts == "" {
		return errors.New("prepare needs -journal and -attempts")
	}
	if configuration.timeout <= 0 {
		return errors.New("prepare needs a positive provider timeout")
	}
	if configuration.providerFn == nil {
		return errors.New("prepare provider factory is nil")
	}
	if _, statErr := os.Lstat(configuration.journal); statErr == nil {
		return fmt.Errorf("world journal %s already exists", configuration.journal)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	repository, err := cistern.OpenAttemptRepository(configuration.attempts)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, repository.Close()) }()
	authored, err := preflightAuthoredAttempts(repository, configuration.attempts)
	if err != nil {
		return err
	}
	for _, entry := range authored {
		if entry.exists {
			return fmt.Errorf("attempt %s already exists; ambiguous attempts are not retried", entry.request.RequestID)
		}
	}
	aion, err := summon(configuration.aion)
	if err != nil {
		return err
	}
	stone, err := chronos.OpenPersistentAionLedger(configuration.journal, aion)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, stone.Release()) }()
	runtime, err := kernel.NewRuntimeOnStone(aion, cistern.AionRun, cistern.KeeperSelf, cistern.Bindings(), stone)
	if err != nil {
		return err
	}
	if _, err := runtime.Begin(); err != nil {
		return err
	}
	provider, err := configuration.providerFn(cistern.ChoiceOrder()[:1])
	if err != nil {
		return err
	}
	if provider == nil {
		return errors.New("provider factory returned nil")
	}
	ctx, cancel := context.WithTimeout(configuration.context, configuration.timeout)
	defer cancel()
	if err := provider.Awaken(ctx); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, provider.Silence(context.Background())) }()

	entry := authored[0]
	attempt, err := resident.New(runtime, entry.request, entry.journal.Checkpoint)
	if err != nil {
		return err
	}
	result, err := attempt.Propose(ctx, provider)
	if err != nil {
		return err
	}
	if result.Status != resident.StatusProposed || result.Record.Answer == "" {
		return fmt.Errorf("proposal status=%s answer=%q", result.Status, result.Record.Answer)
	}
	prayer, err := proposalPrayer(result.Record.Proposal)
	if err != nil {
		return err
	}
	if err := requireAbsentResidentEvents(runtime.History(), runtime.Run(), runtime.Scripture(), prayer); err != nil {
		return fmt.Errorf("cannot establish that the unsubmitted proposal has no world outcome: %w", err)
	}
	reportSavedProposal(configuration.report, result.Record, provider.Calls())
	return nil
}

func continueWorld(configuration options) (err error) {
	if configuration.journal == "" || configuration.attempts == "" {
		return errors.New("continue needs -journal and -attempts")
	}
	if configuration.timeout <= 0 {
		return errors.New("continue needs a positive provider timeout")
	}
	if configuration.pauseAt != nil && *configuration.pauseAt >= cistern.MomentBudget {
		return fmt.Errorf("pause moment must lie in moments 0..%d", cistern.ClockEnd)
	}
	if _, statErr := os.Stat(configuration.journal); statErr != nil {
		return fmt.Errorf("continue requires an existing world journal: %w", statErr)
	}
	if err := requireExistingDirectory(configuration.attempts); err != nil {
		return fmt.Errorf("continue requires an existing attempt directory: %w", err)
	}
	repository, err := cistern.OpenAttemptRepository(configuration.attempts)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, repository.Close()) }()
	authored, err := preflightAuthoredAttempts(repository, configuration.attempts)
	if err != nil {
		return err
	}
	if err := requireClosedWorldJournal(configuration.journal); err != nil {
		return err
	}
	aion, err := summon(configuration.aion)
	if err != nil {
		return err
	}
	stone, err := chronos.OpenPersistentAionLedger(configuration.journal, aion)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, stone.Release()) }()
	runtime, err := kernel.ResumeRuntime(aion, cistern.AionRun, cistern.KeeperSelf, cistern.Bindings(), stone)
	if err != nil {
		return err
	}
	next, err := runtime.NextMoment()
	if err != nil {
		return err
	}
	if next >= cistern.MomentBudget {
		return fmt.Errorf("world is already complete at moment %d; use verify", next)
	}
	if configuration.pauseAt != nil && *configuration.pauseAt < next {
		return fmt.Errorf("pause moment %d precedes the verified next moment %d", *configuration.pauseAt, next)
	}
	if err := assertCompletedPrefix(runtime, next); err != nil {
		return fmt.Errorf("world is not one complete resumable prefix through moment %d: %w", next, err)
	}

	current := authored[int(next)]
	if !current.exists || current.saved.Phase != resident.PhaseProposed {
		return fmt.Errorf("moment %d requires one saved definitely-unsubmitted proposal; phase=%s exists=%t",
			next, current.saved.Phase, current.exists)
	}
	attempt, err := restoreAuthoredProposal(runtime, current.request, current.saved, next, current.journal.Checkpoint)
	if err != nil {
		return err
	}
	for moment := next + 1; moment < cistern.MomentBudget; moment++ {
		if entry := authored[int(moment)]; entry.exists {
			return fmt.Errorf("future attempt %s at moment %d already exists; ambiguous attempts are not retried",
				entry.request.RequestID, moment)
		}
	}

	end := cistern.ClockEnd
	if configuration.pauseAt != nil {
		end = *configuration.pauseAt
	}
	ctx, cancel := context.WithTimeout(configuration.context, configuration.timeout)
	defer cancel()
	var provider *countedOracle
	if end > next {
		if configuration.providerFn == nil {
			return errors.New("continue provider factory is nil")
		}
		choices := cistern.ChoiceOrder()
		provider, err = configuration.providerFn(choices[int(next)+1 : int(end)+1])
		if err != nil {
			return err
		}
		if provider == nil {
			return errors.New("provider factory returned nil")
		}
		if err := provider.Awaken(ctx); err != nil {
			return err
		}
		defer func() { err = errors.Join(err, provider.Silence(context.Background())) }()
	}

	proposal, err := attempt.Propose(ctx, nil)
	if err != nil {
		return err
	}
	if proposal.Status != resident.StatusProposed || proposal.Record.Answer != current.saved.Answer {
		return fmt.Errorf("restored moment %d proposal status=%s answer=%q", next, proposal.Status, proposal.Record.Answer)
	}
	if err := requireCanonicalEqual("restored proposal and saved proposal", proposal.Record.Proposal, current.saved.Proposal); err != nil {
		return err
	}

	var channel *kernel.SubmissionChannel
	if configuration.pauseAt == nil || next < end {
		channel = kernel.NewSubmissionChannel(runtime)
	}
	for moment := next; moment <= end; moment++ {
		entry := authored[int(moment)]
		if moment != next {
			attempt, err = resident.New(runtime, entry.request, entry.journal.Checkpoint)
			if err != nil {
				return err
			}
			proposal, err = attempt.Propose(ctx, provider)
			if err != nil {
				return err
			}
			if proposal.Status != resident.StatusProposed {
				return fmt.Errorf("moment %d proposal status=%s", moment, proposal.Status)
			}
			prayer, err := proposalPrayer(proposal.Record.Proposal)
			if err != nil {
				return err
			}
			if err := requireAbsentResidentEvents(runtime.History(), runtime.Run(), runtime.Scripture(), prayer); err != nil {
				return fmt.Errorf("moment %d proposed prayer does not stand outside world history: %w", moment, err)
			}
		}
		if configuration.pauseAt != nil && moment == end {
			standing, err := runtime.NextMoment()
			if err != nil {
				return err
			}
			if standing != moment || proposal.Record.Phase != resident.PhaseProposed || proposal.Record.Receipt != nil {
				return fmt.Errorf("pause at moment %d did not leave one acknowledged unsubmitted proposal", moment)
			}
			reportSavedProposal(configuration.report, proposal.Record, providerCallCount(provider))
			return nil
		}
		if err := submitAndAdvance(ctx, runtime, channel, attempt, entry.request, configuration.report); err != nil {
			return err
		}
	}
	if err := assertCompleteRun(runtime); err != nil {
		return err
	}
	facts, err := cistern.Facts(runtime)
	if err != nil {
		return err
	}
	digest, err := spec.CanonicalDigest(runtime.History())
	if err != nil {
		return err
	}
	fmt.Fprintf(configuration.report, "complete state=%+v deeds=%d history=%s provider_calls=%d\n",
		facts, len(runtime.History()), digest, providerCallCount(provider))
	return nil
}

type authoredAttemptEntry struct {
	request resident.Request
	journal *cistern.AttemptJournal
	saved   resident.Record
	exists  bool
}

func restoreAuthoredProposal(runtime *kernel.Runtime, request resident.Request, saved resident.Record, next spec.WorldMoment, checkpoint resident.Checkpoint) (*resident.Attempt, error) {
	if saved.ExpectedMoment != next {
		return nil, fmt.Errorf("moment %d saved proposal expects moment %d", next, saved.ExpectedMoment)
	}
	if err := requireCanonicalEqual("saved request and current host request", saved.Request, request); err != nil {
		return nil, err
	}
	attempt, err := resident.Restore(runtime, saved, checkpoint)
	if err != nil {
		return nil, err
	}
	prayer, err := proposalPrayer(saved.Proposal)
	if err != nil {
		return nil, err
	}
	if err := requireAbsentResidentEvents(runtime.History(), runtime.Run(), runtime.Scripture(), prayer); err != nil {
		return nil, fmt.Errorf("moment %d saved proposal does not stand outside world history: %w", next, err)
	}
	return attempt, nil
}

// preflightAuthoredAttempts reserves every identity in the fixed authored run
// while the repository lock is held. Reservation is in memory until a later
// checkpoint, so this scan leaves unused future journals absent on disk.
func preflightAuthoredAttempts(repository *cistern.AttemptRepository, directory string) ([]authoredAttemptEntry, error) {
	authored := make([]authoredAttemptEntry, int(cistern.MomentBudget))
	for moment := spec.WorldMoment(0); moment < cistern.MomentBudget; moment++ {
		authored[int(moment)].request = cistern.RequestFor(moment)
	}
	if err := checkAuthoredAttemptPaths(directory); err != nil {
		return nil, err
	}
	for moment := range authored {
		request := authored[moment].request
		journal, err := repository.Journal(request.RequestID, request.PrayerID)
		if err != nil {
			return nil, fmt.Errorf("preflight authored attempt at moment %d: %w", moment, err)
		}
		saved, exists, err := journal.Latest()
		if err != nil {
			return nil, fmt.Errorf("read authored attempt at moment %d: %w", moment, err)
		}
		authored[moment] = authoredAttemptEntry{
			request: request,
			journal: journal,
			saved:   saved,
			exists:  exists,
		}
	}
	return authored, nil
}

func checkAuthoredAttemptPaths(directory string) error {
	directoryEntries, err := os.ReadDir(directory)
	if err != nil {
		return fmt.Errorf("read authored attempt paths: %w", err)
	}
	for _, directoryEntry := range directoryEntries {
		if !directoryEntry.IsDir() {
			continue
		}
		// Mirror the repository's fixed RequestID.jsonl name and strings.ToLower
		// fold so a skipped directory cannot later occupy a reserved journal path.
		foldedName := strings.ToLower(directoryEntry.Name())
		for moment := spec.WorldMoment(0); moment < cistern.MomentBudget; moment++ {
			if foldedName == strings.ToLower(cistern.RequestFor(moment).RequestID+".jsonl") {
				return fmt.Errorf("authored attempt journal path %s at moment %d is occupied by a directory",
					filepath.Join(directory, directoryEntry.Name()), moment)
			}
		}
	}
	return nil
}

func requireExistingDirectory(path string) error {
	information, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !information.IsDir() {
		return fmt.Errorf("%s is not a directory", path)
	}
	return nil
}

// requireClosedWorldJournal refuses before CHRONOS can mend an unclosed EOF.
// The host trusts this local file path, but it does not treat truncation as a
// read-only interpretation of authored history.
func requireClosedWorldJournal(path string) (err error) {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open world journal read-only: %w", err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	information, err := file.Stat()
	if err != nil {
		return fmt.Errorf("inspect world journal: %w", err)
	}
	if !information.Mode().IsRegular() {
		return fmt.Errorf("world journal %s is not a regular file", path)
	}
	if information.Size() == 0 {
		return fmt.Errorf("world journal %s is empty", path)
	}
	var tail [1]byte
	if _, err := file.ReadAt(tail[:], information.Size()-1); err != nil {
		return fmt.Errorf("read world journal tail: %w", err)
	}
	if tail[0] != '\n' {
		return fmt.Errorf("world journal %s has an unterminated final line; refusing read-time repair", path)
	}
	return nil
}

func requireCanonicalEqual(label string, left, right any) error {
	leftBytes, err := spec.CanonicalBytes(left)
	if err != nil {
		return fmt.Errorf("%s: seal saved value: %w", label, err)
	}
	rightBytes, err := spec.CanonicalBytes(right)
	if err != nil {
		return fmt.Errorf("%s: seal current value: %w", label, err)
	}
	if !bytes.Equal(leftBytes, rightBytes) {
		return fmt.Errorf("%s differ", label)
	}
	return nil
}

func reportSavedProposal(report io.Writer, record resident.Record, providerCalls int) {
	fmt.Fprintf(report,
		"proposal_saved request=%s prayer=%s choice=%s expected_moment=%d provider_calls=%d world_outcome=absent\n",
		record.Request.RequestID, record.Request.PrayerID, record.Answer, record.ExpectedMoment, providerCalls)
}

func providerCallCount(provider *countedOracle) int {
	if provider == nil {
		return 0
	}
	return provider.Calls()
}

func submitAndAdvance(
	ctx context.Context,
	runtime *kernel.Runtime,
	channel *kernel.SubmissionChannel,
	attempt *resident.Attempt,
	request resident.Request,
	report io.Writer,
) error {
	queued, err := attempt.Submit(ctx, channel)
	if err != nil {
		return err
	}
	if queued.Status != resident.StatusSubmitted || queued.Record.Receipt == nil || queued.Record.Receipt.State != "pending" {
		return fmt.Errorf("request %s queue status=%s receipt=%v", request.RequestID, queued.Status, queued.Record.Receipt)
	}
	prayer, err := proposalPrayer(queued.Record.Proposal)
	if err != nil {
		return err
	}
	if err := requireAbsentResidentEvents(runtime.History(), runtime.Run(), runtime.Scripture(), prayer); err != nil {
		return fmt.Errorf("request %s cannot establish an absent world outcome: %w", request.RequestID, err)
	}
	fmt.Fprintf(report, "queue_ack request=%s state=pending serial=%d outcome=absent\n",
		request.RequestID, queued.Record.Receipt.Serial)
	prayers := channel.Drain(queued.Record.ExpectedMoment)
	if len(prayers) != 1 {
		return fmt.Errorf("request %s drained %d prayers", request.RequestID, len(prayers))
	}
	if _, err := runtime.ProcessMoment(queued.Record.ExpectedMoment, prayers); err != nil {
		return fmt.Errorf("moment %d may be partially committed: %w", queued.Record.ExpectedMoment, err)
	}
	outcome, err := cistern.OutcomeFor(runtime.History(), prayer)
	if err != nil {
		return err
	}
	facts, err := cistern.Facts(runtime)
	if err != nil {
		return err
	}
	fmt.Fprintf(report, "world_outcome moment=%d choice=%s type=%s reason=%s state=%+v\n",
		queued.Record.ExpectedMoment, queued.Record.Answer, outcome.Type, outcome.Reason, facts)
	return nil
}

// replayVerified raises the journal and re-executes it against a fresh runtime,
// returning the verified pair. The caller owns the raised ledger and must
// release it. On an error the helper releases it before returning, so a failed
// verification does not leave the journal owned.
func replayVerified(configuration options) (raised *chronos.Ledger, fresh *kernel.Runtime, verification *chronos.Verification, err error) {
	if configuration.journal == "" {
		return nil, nil, nil, errors.New("a verified replay needs -journal")
	}
	recall := chronos.RecallIntactAionJournal
	if !configuration.deliveryPage {
		if err := requireClosedWorldJournal(configuration.journal); err != nil {
			return nil, nil, nil, err
		}
		recall = chronos.RecallAionJournal
	}
	var aion *genesis.SummonedRealm
	if configuration.boundedView {
		aion, err = summonBoundedView(configuration.aion)
	} else {
		aion, err = summon(configuration.aion)
	}
	if err != nil {
		return nil, nil, nil, err
	}
	if configuration.boundedView {
		raised, err = chronos.RecallIntactAionJournalWithLimit(configuration.journal, aion, viewMaxJournalBytes)
	} else {
		raised, err = recall(configuration.journal, aion)
	}
	if err != nil {
		return nil, nil, nil, err
	}
	// Capture the opened ledger before an explicit error return clears the
	// named result. Cleanup must release the resource, not the result slot.
	defer func(opened *chronos.Ledger) {
		if err != nil {
			err = errors.Join(err, opened.Release())
			raised = nil
		}
	}(raised)
	fresh, err = kernel.NewRuntime(aion, cistern.AionRun, cistern.KeeperSelf, cistern.Bindings())
	if err != nil {
		return nil, nil, nil, err
	}
	verification, err = raised.Verify(fresh, aion.GenesisCheckpoint())
	if err != nil {
		return nil, nil, nil, err
	}
	if !verification.Verified() {
		return nil, nil, nil, fmt.Errorf("verification replay diverged: %v", verification.Divergence)
	}
	return raised, fresh, verification, nil
}

func verify(configuration options) (err error) {
	raised, fresh, verification, err := replayVerified(configuration)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, raised.Release()) }()
	if err := assertCompleteRun(fresh); err != nil {
		return fmt.Errorf("verified history does not contain one complete six-moment host run (incomplete prefix refused): %w", err)
	}
	facts, err := cistern.Facts(fresh)
	if err != nil {
		return err
	}
	fmt.Fprintf(configuration.report, "verified deeds=%d state=%+v provider_route=disabled\n",
		verification.Deeds, facts)
	return nil
}

// why answers one recorded denial from the replayed stone. It shares verify's
// raise and replay, so the answer cannot be produced from unverified bytes, and
// it constructs no provider: the denial, its reason, its law, its read writers,
// and its ancestry are all recorded.
func why(configuration options) (err error) {
	raised, fresh, _, err := replayVerified(configuration)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, raised.Release()) }()
	history := fresh.History()
	if len(history) == 0 {
		return errors.New("why: the verified runtime bears no history")
	}
	event, err := resident.DenialEventFor(history, configuration.event)
	if err != nil {
		return err
	}
	answer, err := fresh.WhyEvent(event)
	if err != nil {
		return err
	}
	refusal, err := resident.RefusalFor(answer)
	if err != nil {
		return err
	}
	canonical, err := spec.CanonicalBytes(refusal)
	if err != nil {
		return err
	}
	// Finish storage cleanup before publishing a successful answer. The defer
	// still owns early failures; Release is idempotent after this handoff.
	if err := raised.Release(); err != nil {
		return err
	}
	_, err = fmt.Fprintf(configuration.report, "%s\n", canonical)
	return err
}

func control(configuration options) (err error) {
	if configuration.timeout <= 0 {
		return errors.New("control needs a positive provider timeout")
	}
	aion, err := summon(configuration.aion)
	if err != nil {
		return err
	}
	runtime, err := kernel.NewRuntime(aion, cistern.AionRun, cistern.KeeperSelf, cistern.Bindings())
	if err != nil {
		return err
	}
	if _, err := runtime.Begin(); err != nil {
		return err
	}
	if configuration.providerFn == nil {
		return errors.New("control provider factory is nil")
	}
	provider, err := configuration.providerFn(cistern.ChoiceOrder())
	if err != nil {
		return err
	}
	if provider == nil {
		return errors.New("provider factory returned nil")
	}
	ctx, cancel := context.WithTimeout(configuration.context, configuration.timeout)
	defer cancel()
	if err := provider.Awaken(ctx); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, provider.Silence(context.Background())) }()
	channel := kernel.NewSubmissionChannel(runtime)
	for moment := spec.WorldMoment(0); moment < cistern.MomentBudget; moment++ {
		request := cistern.RequestFor(moment)
		checkpoint := newMemoryCheckpoint()
		attempt, err := resident.New(runtime, request, checkpoint.save)
		if err != nil {
			return err
		}
		if _, err := attempt.Propose(ctx, provider); err != nil {
			return err
		}
		if err := submitAndAdvance(ctx, runtime, channel, attempt, request, configuration.report); err != nil {
			return err
		}
	}
	if configuration.provider == "scripted" {
		if err := assertCompleteFixture(runtime); err != nil {
			return err
		}
	}
	digest, err := spec.CanonicalDigest(runtime.History())
	if err != nil {
		return err
	}
	fmt.Fprintf(configuration.report, "control deeds=%d history=%s provider_calls=%d\n",
		len(runtime.History()), digest, provider.Calls())
	return nil
}

func summon(path string) (*genesis.SummonedRealm, error) {
	if path == "" {
		return nil, errors.New("mode needs -aion")
	}
	host, err := cistern.HostRegistry()
	if err != nil {
		return nil, err
	}
	return genesis.SummonRealmFile(path, host)
}

func assertCompleteFixture(runtime *kernel.Runtime) error {
	trial := cistern.AuthoredTrial()
	for _, step := range trial {
		expectedPrayer, err := cistern.PrayerFor(step.Moment, step.Choice)
		if err != nil {
			return err
		}
		outcome, err := cistern.OutcomeFor(runtime.History(), expectedPrayer)
		if err != nil {
			return err
		}
		if outcome != step.Outcome {
			return fmt.Errorf("moment %d outcome=%+v want=%+v", step.Moment, outcome, step.Outcome)
		}
	}
	facts, err := cistern.Facts(runtime)
	if err != nil {
		return err
	}
	if want := trial[len(trial)-1].State; facts != want {
		return fmt.Errorf("final state=%+v want=%+v", facts, want)
	}
	return nil
}

// assertCompleteRun accepts every complete sequence of host-authored choices.
// Verification replay has already established that the deeds obey the world;
// this check establishes only that all six author moments and their exact
// cause-to-outcome pairs are present. Goal achievement belongs to the host.
func assertCompleteRun(runtime *kernel.Runtime) error {
	return assertCompletedPrefix(runtime, cistern.MomentBudget)
}

// assertCompletedPrefix requires one exact host-offered resident prayer and
// one exact linked outcome for every completed moment, with no other deeds
// after genesis. ResumeRuntime establishes replay agreement; this host check
// establishes that NextMoment was reached by the authored interaction shape.
func assertCompletedPrefix(runtime *kernel.Runtime, completed spec.WorldMoment) error {
	if runtime == nil {
		return errors.New("cistern runtime is nil")
	}
	if completed > cistern.MomentBudget {
		return fmt.Errorf("completed prefix %d exceeds moment budget %d", completed, cistern.MomentBudget)
	}
	history := runtime.History()
	if err := validateCisternHistory(history, runtime.Run(), runtime.Scripture()); err != nil {
		return err
	}
	wantDeeds := 1 + 2*int(completed)
	if len(history) != wantDeeds {
		return fmt.Errorf("prefix through moment %d has %d deeds, want %d", completed, len(history), wantDeeds)
	}
	seen := make(map[spec.WorldMoment]struct{}, int(completed))
	for _, deed := range history[1:] {
		moment := deed.Event.WorldTime
		if moment >= completed {
			return fmt.Errorf("deed %q advances at or beyond uncompleted moment %d", deed.Event.Type, completed)
		}
		switch deed.Event.Type {
		case "granted", "denied":
			continue
		case "prayer.resident-will":
			// Validate the prayer and its unique linked outcome below.
		default:
			return fmt.Errorf("completed cistern prefix contains unexpected deed type %q", deed.Event.Type)
		}
		if _, exists := seen[moment]; exists {
			return fmt.Errorf("moment %d has more than one resident prayer", moment)
		}
		var payload struct {
			Prayer spec.Prayer `json:"prayer"`
		}
		if err := json.Unmarshal(deed.Event.Payload, &payload); err != nil {
			return fmt.Errorf("moment %d resident prayer payload: %w", moment, err)
		}
		matched, err := matchesOfferedPrayer(moment, payload.Prayer)
		if err != nil {
			return err
		}
		if !matched {
			return fmt.Errorf("moment %d prayer is not one complete host-authored choice", moment)
		}
		if _, err := cistern.OutcomeFor(history, payload.Prayer); err != nil {
			return fmt.Errorf("moment %d exact outcome: %w", moment, err)
		}
		seen[moment] = struct{}{}
	}
	for moment := spec.WorldMoment(0); moment < completed; moment++ {
		if _, exists := seen[moment]; !exists {
			return fmt.Errorf("moment %d has no resident prayer and linked outcome", moment)
		}
	}
	return nil
}

func validateCisternHistory(history []chronos.AionDecree, run spec.RunID, scripture spec.Hash) error {
	if len(history) == 0 {
		return errors.New("world history is unavailable or empty")
	}
	genesis := history[0]
	if genesis.Event.Type != "administration.genesis" || genesis.Event.Origin != spec.OriginAdministrative ||
		genesis.Event.RunID != run || genesis.Event.AionContentHash != scripture ||
		genesis.Event.LedgerPosition != 1 || genesis.Event.WorldTime != 0 ||
		genesis.Cause != "" || len(genesis.Event.CausalParents) != 0 || genesis.Checkpoint == nil ||
		genesis.Checkpoint.EventID != genesis.Event.EventID ||
		genesis.Checkpoint.LedgerPosition != genesis.Event.LedgerPosition ||
		genesis.Checkpoint.WorldTime != genesis.Event.WorldTime {
		return errors.New("world history does not carry the expected cistern genesis prefix")
	}
	if err := genesis.Event.Sanctify(); err != nil {
		return fmt.Errorf("cistern genesis prefix is malformed: %w", err)
	}
	for index, deed := range history {
		position := spec.LedgerPosition(index + 1)
		if deed.Event.LedgerPosition != position || deed.Event.RunID != run || deed.Event.AionContentHash != scripture {
			return fmt.Errorf("world history leaves the expected cistern run at ledger position %d", position)
		}
	}
	return nil
}

// requireAbsentResidentEvents recognizes the available prefix returned by this
// cistern runtime, then refuses any resident-will or adjudication event carrying
// the expected PrayerID. Runtime.History remains the verification gate; this
// helper does not turn caller-built decree slices into verified history.
func requireAbsentResidentEvents(
	history []chronos.AionDecree,
	run spec.RunID,
	scripture spec.Hash,
	expected spec.Prayer,
) error {
	if expected.RunID != run {
		return fmt.Errorf("expected prayer run %q differs from runtime %q", expected.RunID, run)
	}
	if err := validateCisternHistory(history, run, scripture); err != nil {
		return err
	}
	want, err := spec.CanonicalBytes(expected)
	if err != nil {
		return fmt.Errorf("seal expected prayer: %w", err)
	}
	for index, deed := range history {
		position := spec.LedgerPosition(index + 1)
		if deed.Event.WorldTime > expected.RequestedAt {
			return fmt.Errorf("world history advances beyond expected moment %d", expected.RequestedAt)
		}
		switch deed.Event.Type {
		case "prayer.resident-will", "granted", "denied", "error":
		default:
			continue
		}
		var payload struct {
			Prayer spec.Prayer `json:"prayer"`
		}
		if err := json.Unmarshal(deed.Event.Payload, &payload); err != nil {
			return fmt.Errorf("ledger position %d %s payload: %w", position, deed.Event.Type, err)
		}
		if payload.Prayer.IntentID != expected.IntentID {
			continue
		}
		got, err := spec.CanonicalBytes(payload.Prayer)
		if err != nil {
			return fmt.Errorf("ledger position %d prayer: %w", position, err)
		}
		if !bytes.Equal(got, want) {
			return fmt.Errorf("ledger position %d reuses PrayerID %q for different prayer bytes", position, expected.IntentID)
		}
		return fmt.Errorf("ledger position %d already contains %s for prayer %q", position, deed.Event.Type, expected.IntentID)
	}
	return nil
}

func matchesOfferedPrayer(moment spec.WorldMoment, prayer spec.Prayer) (bool, error) {
	got, err := spec.CanonicalBytes(prayer)
	if err != nil {
		return false, fmt.Errorf("moment %d seal resident prayer: %w", moment, err)
	}
	for _, choice := range cistern.RequestFor(moment).Choices {
		expected, err := cistern.PrayerFor(moment, choice.ID)
		if err != nil {
			return false, err
		}
		want, err := spec.CanonicalBytes(expected)
		if err != nil {
			return false, fmt.Errorf("moment %d seal host choice %q: %w", moment, choice.ID, err)
		}
		if bytes.Equal(got, want) {
			return true, nil
		}
	}
	return false, nil
}

func proposalPrayer(envelope *spec.SubmissionEnvelope) (spec.Prayer, error) {
	if envelope == nil {
		return spec.Prayer{}, errors.New("proposal has no submission envelope")
	}
	var prayer spec.Prayer
	if err := json.Unmarshal(envelope.Prayer, &prayer); err != nil {
		return spec.Prayer{}, fmt.Errorf("decode proposed prayer: %w", err)
	}
	if err := prayer.Sanctify(); err != nil {
		return spec.Prayer{}, fmt.Errorf("refuse proposed prayer: %w", err)
	}
	return prayer, nil
}

type countedOracle struct {
	inner oracle.Oracle
	seal  sync.Mutex
	calls int
}

func (provider *countedOracle) Name() string                      { return provider.inner.Name() }
func (provider *countedOracle) Awaken(ctx context.Context) error  { return provider.inner.Awaken(ctx) }
func (provider *countedOracle) Silence(ctx context.Context) error { return provider.inner.Silence(ctx) }
func (provider *countedOracle) Calls() int {
	provider.seal.Lock()
	defer provider.seal.Unlock()
	return provider.calls
}
func (provider *countedOracle) Commune(ctx context.Context, petition *oracle.Petition) (*oracle.Revelation, error) {
	provider.seal.Lock()
	provider.calls++
	provider.seal.Unlock()
	return provider.inner.Commune(ctx, petition)
}
func (provider *countedOracle) CommuneStream(ctx context.Context, petition *oracle.Petition) (<-chan oracle.Fragment, error) {
	return provider.inner.CommuneStream(ctx, petition)
}

func configuredProvider(configuration options, script []string) (*countedOracle, error) {
	var selected oracle.Oracle
	switch configuration.provider {
	case "scripted":
		selected = cistern.NewScriptedOracle(script...)
	case "openai":
		if configuration.endpoint == "" || configuration.model == "" || configuration.keyEnv == "" {
			return nil, errors.New("openai provider needs explicit -endpoint, -model, and -key-env")
		}
		key := os.Getenv(configuration.keyEnv)
		if key == "" {
			return nil, fmt.Errorf("environment variable %s is empty", configuration.keyEnv)
		}
		selected = oracle.NewOpenAI(configuration.model, oracle.WithEndpoint(configuration.endpoint), oracle.WithKey(key))
	default:
		return nil, fmt.Errorf("unknown provider %q", configuration.provider)
	}
	return &countedOracle{inner: selected}, nil
}

type memoryCheckpoint struct {
	revision uint64
	hash     spec.Hash
}

func newMemoryCheckpoint() *memoryCheckpoint { return &memoryCheckpoint{} }

func (checkpoint *memoryCheckpoint) save(expected uint64, next resident.Record) error {
	if expected != checkpoint.revision || next.Revision != expected+1 {
		return errors.New("control checkpoint revision conflict")
	}
	if checkpoint.revision != 0 && checkpoint.hash != next.InputHash {
		return errors.New("control checkpoint input changed")
	}
	checkpoint.revision = next.Revision
	checkpoint.hash = next.InputHash
	return nil
}
