package resident

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"

	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/proto/spec"
)

// Attempt owns one logical decision in one process. Its operation lock admits
// one transition at a time; a Checkpoint arbitrates separate instances.
type Attempt struct {
	seal          sync.Mutex
	runtime       *kernel.Runtime
	checkpoint    Checkpoint
	record        Record
	submittedHere bool
	uncertain     error
}

// New captures the current runtime's most recent matching authorized Percept
// and next moment, freezes the input, and checkpoints PhasePrepared before any
// provider can be called.
func New(runtime *kernel.Runtime, request Request, save Checkpoint) (*Attempt, error) {
	if runtime == nil {
		return nil, fmt.Errorf("%w: runtime is nil", ErrInvalidRequest)
	}
	if save == nil {
		return nil, fmt.Errorf("%w: checkpoint is nil", ErrInvalidRequest)
	}
	request = ownRequest(request)
	if err := validateRequest(request); err != nil {
		return nil, err
	}
	moment, percept, err := captureLatestPercept(runtime, request)
	if err != nil {
		return nil, err
	}
	version := RecordVersion
	if request.Content != nil {
		version = ContentRecordVersion
	}
	record := Record{
		Version:        version,
		Revision:       1,
		RunID:          runtime.Run(),
		Scripture:      runtime.Scripture(),
		Request:        request,
		ExpectedMoment: moment,
		Percept:        percept,
		Phase:          PhasePrepared,
	}
	petition, err := petitionFor(record)
	if err != nil {
		return nil, err
	}
	record.InputHash, err = hashInput(record, petition)
	if err != nil {
		return nil, fmt.Errorf("%w: seal immutable input: %v", ErrInvalidRequest, err)
	}
	if err := validateEveryChoice(record); err != nil {
		return nil, err
	}
	if err := invokeCheckpoint(save, 0, ownRecord(record)); err != nil {
		return nil, errors.Join(ErrUnknown, fmt.Errorf("resident: checkpoint prepared: %w", err))
	}
	return &Attempt{runtime: runtime, checkpoint: save, record: ownRecord(record)}, nil
}

// Restore validates an acknowledged Record against the current runtime and
// returns an Attempt without crossing a provider or submission boundary.
func Restore(runtime *kernel.Runtime, saved Record, save Checkpoint) (*Attempt, error) {
	if runtime == nil {
		return nil, fmt.Errorf("%w: runtime is nil", ErrInvalidRequest)
	}
	if save == nil {
		return nil, fmt.Errorf("%w: checkpoint is nil", ErrInvalidRequest)
	}
	record := ownRecord(saved)
	if (record.Version != RecordVersion && record.Version != ContentRecordVersion) || record.Revision == 0 {
		return nil, fmt.Errorf("%w: record version %d revision %d", ErrInvalidRequest, record.Version, record.Revision)
	}
	if (record.Version == ContentRecordVersion) != (record.Request.Content != nil) {
		return nil, fmt.Errorf("%w: record version %d does not match its request mode", ErrInvalidRequest, record.Version)
	}
	if record.RunID != runtime.Run() || record.Scripture != runtime.Scripture() {
		return nil, fmt.Errorf("%w: record run or scripture differs from runtime", ErrConflict)
	}
	if err := validateRequest(record.Request); err != nil {
		return nil, err
	}
	if record.Percept.SelfID != record.Request.SelfID ||
		record.Percept.IncarnationID != record.Request.IncarnationID ||
		record.Percept.MindEpochID != record.Request.MindEpochID {
		return nil, fmt.Errorf("%w: saved percept and request standing differ", ErrConflict)
	}
	if err := record.Percept.Sanctify(); err != nil {
		return nil, fmt.Errorf("%w: saved percept: %v", ErrInvalidRequest, err)
	}
	if err := validateSavedPercept(runtime, record); err != nil {
		return nil, err
	}
	petition, err := petitionFor(record)
	if err != nil {
		return nil, err
	}
	digest, err := hashInput(record, petition)
	if err != nil {
		return nil, fmt.Errorf("%w: seal saved input: %v", ErrInvalidRequest, err)
	}
	if digest != record.InputHash {
		return nil, fmt.Errorf("%w: immutable input hash differs", ErrConflict)
	}
	if err := validateEveryChoice(record); err != nil {
		return nil, err
	}
	if err := validatePhase(record); err != nil {
		return nil, err
	}
	return &Attempt{
		runtime: runtime, checkpoint: save, record: ownRecord(record),
	}, nil
}

// Snapshot returns an owned copy of the latest checkpoint acknowledgement.
// It says nothing about whether a host actually persisted that acknowledgement.
func (a *Attempt) Snapshot() Record {
	if a == nil {
		return Record{}
	}
	a.seal.Lock()
	defer a.seal.Unlock()
	return ownRecord(a.record)
}

// Propose checkpoints the provider boundary, calls Commune exactly once, and
// saves one strict offered choice and its host-built envelope.
func (a *Attempt) Propose(ctx context.Context, provider oracle.Oracle) (Result, error) {
	if a == nil {
		return Result{Status: StatusUnknown}, fmt.Errorf("%w: attempt is nil", ErrUnknown)
	}
	a.seal.Lock()
	defer a.seal.Unlock()
	if a.uncertain != nil {
		return ownResult(StatusUnknown, a.record), a.uncertain
	}
	switch a.record.Phase {
	case PhaseProposed:
		return ownResult(StatusProposed, a.record), nil
	case PhaseSubmitted:
		if !a.submittedHere {
			return ownResult(StatusUnknown, a.record), ErrUnknown
		}
		return ownResult(StatusSubmitted, a.record), nil
	case PhaseStopped:
		return ownResult(StatusStopped, a.record), ErrStopped
	case PhaseProviderStarted, PhaseSubmissionStarted:
		return ownResult(StatusUnknown, a.record), ErrUnknown
	case PhasePrepared:
		// Continue below.
	default:
		return ownResult(StatusUnknown, a.record), fmt.Errorf("%w: phase %q", ErrUnknown, a.record.Phase)
	}
	if ctx == nil {
		return a.stop(nil, nil, fmt.Errorf("%w: context is nil", ErrInvalidRequest))
	}
	if err := ctx.Err(); err != nil {
		return a.stop(ctx, nil, err)
	}
	if nilOracle(provider) {
		return a.stop(ctx, nil, fmt.Errorf("%w: provider is nil", ErrInvalidRequest))
	}
	moment, err := a.runtime.NextMoment()
	if err != nil {
		return a.stop(ctx, nil, fmt.Errorf("resident: read next moment before provider: %w", err))
	}
	if moment != a.record.ExpectedMoment {
		return a.stop(ctx, nil, fmt.Errorf("%w: expected %d, current %d", ErrStaleMoment, a.record.ExpectedMoment, moment))
	}

	started := ownRecord(a.record)
	started.Phase = PhaseProviderStarted
	if err := a.advance(ctx, started, "provider-started"); err != nil {
		return ownResult(StatusUnknown, a.record), err
	}
	if err := ctx.Err(); err != nil {
		return a.stop(ctx, nil, err)
	}
	petition, err := petitionFor(a.record)
	if err != nil {
		a.uncertain = errors.Join(ErrUnknown, err)
		return ownResult(StatusUnknown, a.record), a.uncertain
	}
	revelation, providerErr := invokeProvider(provider, ctx, ownPetition(petition))
	cancelErr := ctx.Err()
	limit := replyLimit(a.record)
	if cancelErr != nil {
		var captured *string
		if revelation != nil && len(revelation.Content) <= limit {
			answer := revelation.Content
			captured = &answer
		}
		return a.stop(ctx, captured, cancelErr, providerErr)
	}
	if errors.Is(providerErr, oracle.ErrCompletionRefused) {
		// The provider returned an observed but unusable reply. Checkpoint the
		// refusal instead of leaving a started call with no local outcome.
		return a.stop(ctx, nil, providerErr)
	}
	if providerErr != nil {
		a.uncertain = errors.Join(ErrUnknown, fmt.Errorf("resident: provider call: %w", providerErr))
		return ownResult(StatusUnknown, a.record), a.uncertain
	}
	if revelation == nil {
		return a.stop(ctx, nil, fmt.Errorf("%w: provider returned no revelation", ErrInvalidAnswer))
	}
	if len(revelation.Content) > limit {
		return a.stop(ctx, nil, fmt.Errorf("%w: reply is %d bytes, limit %d", ErrInvalidAnswer, len(revelation.Content), limit))
	}
	answer := revelation.Content
	if content := a.record.Request.Content; content != nil {
		if err := validateContentAnswer(*content, answer); err != nil {
			return a.stop(ctx, &answer, err)
		}
	} else {
		answer = strings.TrimSpace(answer)
		if answer == "" {
			return a.stop(ctx, &answer, fmt.Errorf("%w: reply is empty", ErrInvalidAnswer))
		}
		if _, offered := choiceByID(a.record.Request, answer); !offered {
			return a.stop(ctx, &answer, fmt.Errorf("%w: %q is not an offered choice", ErrInvalidAnswer, answer))
		}
	}
	proposal, err := buildProposal(a.record, answer)
	if err != nil {
		return a.stop(ctx, &answer, err)
	}
	proposed := ownRecord(a.record)
	proposed.Phase = PhaseProposed
	proposed.Answer = answer
	proposed.Proposal = proposal
	if err := a.advance(ctx, proposed, "proposed"); err != nil {
		return ownResult(StatusUnknown, a.record), err
	}
	return ownResult(StatusProposed, a.record), nil
}

// Submit rechecks the frozen moment, checkpoints the submission boundary, and
// passes only the saved envelope to the supplied channel. It never drains or
// advances the Runtime.
func (a *Attempt) Submit(ctx context.Context, channel *kernel.SubmissionChannel) (Result, error) {
	if a == nil {
		return Result{Status: StatusUnknown}, fmt.Errorf("%w: attempt is nil", ErrUnknown)
	}
	a.seal.Lock()
	defer a.seal.Unlock()
	if a.uncertain != nil {
		return ownResult(StatusUnknown, a.record), a.uncertain
	}
	switch a.record.Phase {
	case PhaseSubmitted:
		if !a.submittedHere {
			return ownResult(StatusUnknown, a.record), ErrUnknown
		}
		return ownResult(StatusSubmitted, a.record), nil
	case PhaseStopped:
		return ownResult(StatusStopped, a.record), ErrStopped
	case PhaseProviderStarted, PhaseSubmissionStarted:
		return ownResult(StatusUnknown, a.record), ErrUnknown
	case PhasePrepared:
		return ownResult(StatusPrepared, a.record), ErrNotProposed
	case PhaseProposed:
		// Continue below.
	default:
		return ownResult(StatusUnknown, a.record), fmt.Errorf("%w: phase %q", ErrUnknown, a.record.Phase)
	}
	if ctx == nil {
		return a.stop(nil, nil, fmt.Errorf("%w: context is nil", ErrInvalidRequest))
	}
	if err := ctx.Err(); err != nil {
		return a.stop(ctx, nil, err)
	}
	if channel == nil {
		return a.stop(ctx, nil, fmt.Errorf("%w: submission channel is nil", ErrInvalidRequest))
	}
	moment, err := a.runtime.NextMoment()
	if err != nil {
		return a.stop(ctx, nil, fmt.Errorf("resident: read next moment before submission: %w", err))
	}
	if moment != a.record.ExpectedMoment {
		return a.stop(ctx, nil, fmt.Errorf("%w: expected %d, current %d", ErrStaleMoment, a.record.ExpectedMoment, moment))
	}

	started := ownRecord(a.record)
	started.Phase = PhaseSubmissionStarted
	if err := a.advance(ctx, started, "submission-started"); err != nil {
		return ownResult(StatusUnknown, a.record), err
	}
	if err := ctx.Err(); err != nil {
		return a.stop(ctx, nil, err)
	}

	answer, submitErr := invokeSubmit(channel, *ownEnvelope(a.record.Proposal))
	cancelErr := ctx.Err()
	if submitErr != nil {
		if errors.Is(submitErr, errSubmissionPanic) {
			a.uncertain = errors.Join(ErrUnknown, submitErr, cancelErr)
			return ownResult(StatusUnknown, a.record), a.uncertain
		}
		return a.stop(ctx, nil, submitErr, cancelErr)
	}
	if answer.State != "pending" || answer.PrayerID != a.record.Request.PrayerID || answer.Serial == 0 {
		unexpected := fmt.Errorf("%w: channel answered state=%q prayer=%q serial=%d",
			ErrConflict, answer.State, answer.PrayerID, answer.Serial)
		a.uncertain = errors.Join(ErrUnknown, unexpected, cancelErr)
		return ownResult(StatusUnknown, a.record), a.uncertain
	}
	submitted := ownRecord(a.record)
	submitted.Phase = PhaseSubmitted
	submitted.Receipt = &answer
	if cancelErr != nil {
		submitted.Reasons = append(submitted.Reasons, cancelErr.Error())
	}
	if err := a.advance(ctx, submitted, "submitted"); err != nil {
		a.uncertain = errors.Join(err, cancelErr)
		return ownResult(StatusUnknown, a.record), a.uncertain
	}
	a.submittedHere = true
	if cancelErr == nil {
		cancelErr = ctx.Err()
	}
	return ownResult(StatusSubmitted, a.record), cancelErr
}

func (a *Attempt) advance(ctx context.Context, next Record, name string) error {
	if a.record.Revision == ^uint64(0) {
		a.uncertain = errors.Join(ErrUnknown, errors.New("resident: record revision overflow"))
		return a.uncertain
	}
	next.Version = a.record.Version
	next.Revision = a.record.Revision + 1
	next.InputHash = a.record.InputHash
	argument := ownRecord(next)
	if err := invokeCheckpoint(a.checkpoint, a.record.Revision, argument); err != nil {
		var cancelErr error
		if ctx != nil {
			cancelErr = ctx.Err()
		}
		a.uncertain = errors.Join(ErrUnknown, fmt.Errorf("resident: checkpoint %s: %w", name, err), cancelErr)
		return a.uncertain
	}
	a.record = ownRecord(next)
	return nil
}

func (a *Attempt) stop(ctx context.Context, capturedAnswer *string, causes ...error) (Result, error) {
	stopped := ownRecord(a.record)
	stopped.Phase = PhaseStopped
	stopped.Receipt = nil
	if capturedAnswer != nil {
		stopped.Answer = *capturedAnswer
	}
	joined := joinNonNil(causes...)
	if joined == nil {
		joined = ErrStopped
	}
	for _, cause := range causes {
		if cause != nil {
			stopped.Reasons = append(stopped.Reasons, cause.Error())
		}
	}
	if len(stopped.Reasons) == 0 {
		stopped.Reasons = []string{joined.Error()}
	}
	if err := a.advance(ctx, stopped, "stopped"); err != nil {
		a.uncertain = errors.Join(err, joined)
		return ownResult(StatusUnknown, a.record), a.uncertain
	}
	return ownResult(StatusStopped, a.record), joined
}

func validateEveryChoice(record Record) error {
	for _, choice := range record.Request.Choices {
		if _, err := buildProposal(record, choice.ID); err != nil {
			return err
		}
	}
	return nil
}

func validatePhase(record Record) error {
	invalid := func(reason string) error {
		return fmt.Errorf("%w: phase %q %s", ErrInvalidRequest, record.Phase, reason)
	}
	switch record.Phase {
	case PhasePrepared:
		if record.Revision != 1 {
			return invalid(fmt.Sprintf("requires revision 1, has %d", record.Revision))
		}
		if record.Answer != "" || record.Proposal != nil || record.Receipt != nil || len(record.Reasons) != 0 {
			return invalid("carries later-phase fields")
		}
	case PhaseProviderStarted:
		if record.Revision != 2 {
			return invalid(fmt.Sprintf("requires revision 2, has %d", record.Revision))
		}
		if record.Answer != "" || record.Proposal != nil || record.Receipt != nil || len(record.Reasons) != 0 {
			return invalid("carries later-phase fields")
		}
	case PhaseProposed:
		if record.Revision != 3 {
			return invalid(fmt.Sprintf("requires revision 3, has %d", record.Revision))
		}
		if record.Answer == "" || record.Proposal == nil || record.Receipt != nil || len(record.Reasons) != 0 {
			return invalid("lacks one saved proposal or carries a receipt")
		}
		rebuilt, err := buildProposal(record, record.Answer)
		if err != nil || !sameProposal(record.Proposal, rebuilt) {
			return fmt.Errorf("%w: saved proposal does not match frozen choice", ErrConflict)
		}
	case PhaseSubmissionStarted:
		if record.Revision != 4 {
			return invalid(fmt.Sprintf("requires revision 4, has %d", record.Revision))
		}
		if record.Answer == "" || record.Proposal == nil || record.Receipt != nil || len(record.Reasons) != 0 {
			return invalid("lacks one saved proposal or carries a receipt")
		}
		rebuilt, err := buildProposal(record, record.Answer)
		if err != nil || !sameProposal(record.Proposal, rebuilt) {
			return fmt.Errorf("%w: saved proposal does not match frozen choice", ErrConflict)
		}
	case PhaseSubmitted:
		if record.Revision != 5 {
			return invalid(fmt.Sprintf("requires revision 5, has %d", record.Revision))
		}
		if record.Answer == "" || record.Proposal == nil || record.Receipt == nil {
			return invalid("lacks proposal or queue receipt")
		}
		rebuilt, err := buildProposal(record, record.Answer)
		if err != nil || !sameProposal(record.Proposal, rebuilt) {
			return fmt.Errorf("%w: submitted proposal does not match frozen choice", ErrConflict)
		}
		if record.Receipt.State != "pending" || record.Receipt.PrayerID != record.Request.PrayerID || record.Receipt.Serial == 0 {
			return fmt.Errorf("%w: submitted record has no exact pending receipt", ErrConflict)
		}
	case PhaseStopped:
		if record.Receipt != nil || len(record.Reasons) == 0 {
			return invalid("has a receipt or no reason")
		}
		switch record.Revision {
		case 2:
			if record.Answer != "" || record.Proposal != nil {
				return invalid("at revision 2 carries provider output")
			}
		case 3:
			if record.Proposal != nil {
				return invalid("at revision 3 carries a proposal")
			}
		case 4, 5:
			if record.Answer == "" || record.Proposal == nil {
				return invalid(fmt.Sprintf("at revision %d lacks the frozen proposal", record.Revision))
			}
			rebuilt, err := buildProposal(record, record.Answer)
			if err != nil || !sameProposal(record.Proposal, rebuilt) {
				return fmt.Errorf("%w: stopped proposal does not match frozen choice", ErrConflict)
			}
		default:
			return invalid(fmt.Sprintf("has impossible revision %d", record.Revision))
		}
	default:
		return invalid("is unknown")
	}
	return nil
}

// MatchesProviderAnswer compares an accepted attempt to the original return
// without rewriting the call log. The live adapter bounds bytes before
// normalizing a choice ID. Free-form content must match byte for byte.
func (record Record) MatchesProviderAnswer(raw string) bool {
	if len(raw) > replyLimit(record) || record.Answer == "" {
		return false
	}
	if record.Request.Content == nil {
		raw = strings.TrimSpace(raw)
	}
	return raw == record.Answer
}

func replyLimit(record Record) int {
	if content := record.Request.Content; content != nil {
		return content.MaxBytes
	}
	return maxReplyBytes
}

func nilOracle(provider oracle.Oracle) bool {
	if provider == nil {
		return true
	}
	value := reflect.ValueOf(provider)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

func invokeCheckpoint(save Checkpoint, revision uint64, record Record) (err error) {
	defer func() {
		if failure := recover(); failure != nil {
			switch value := failure.(type) {
			case error:
				err = fmt.Errorf("checkpoint panicked: %w", value)
			default:
				err = fmt.Errorf("checkpoint panicked: %v", value)
			}
		}
	}()
	return save(revision, record)
}

func invokeProvider(provider oracle.Oracle, ctx context.Context, petition oracle.Petition) (revelation *oracle.Revelation, err error) {
	defer func() {
		if failure := recover(); failure != nil {
			switch value := failure.(type) {
			case error:
				err = fmt.Errorf("provider panicked: %w", value)
			default:
				err = fmt.Errorf("provider panicked: %v", value)
			}
		}
	}()
	return provider.Commune(ctx, &petition)
}

func invokeSubmit(channel *kernel.SubmissionChannel, envelope spec.SubmissionEnvelope) (answer kernel.SubmissionAnswer, err error) {
	defer func() {
		if failure := recover(); failure != nil {
			switch value := failure.(type) {
			case error:
				err = errors.Join(errSubmissionPanic, fmt.Errorf("submission panicked: %w", value))
			default:
				err = errors.Join(errSubmissionPanic, fmt.Errorf("submission panicked: %v", value))
			}
		}
	}()
	return channel.Submit(envelope)
}

var errSubmissionPanic = errors.New("resident: submission boundary panicked")

func joinNonNil(values ...error) error {
	nonNil := make([]error, 0, len(values))
	for _, value := range values {
		if value != nil {
			nonNil = append(nonNil, value)
		}
	}
	return errors.Join(nonNil...)
}
