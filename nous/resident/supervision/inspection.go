package supervision

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

// OperatorAccess is an explicit caller attestation for local physical access.
// It is not authentication, a resident capability, or a memory-policy override.
type OperatorAccess struct {
	TrustedOperator bool `json:"trusted_operator"`
	IncludePrivate  bool `json:"include_private"`
}

type InspectionBinding struct {
	Hosted *kernel.HostedRealm
	Config Config
}

// FileEvidence describes captured bytes. If Unknowns names this file's
// valid prefix as undetermined, zero means no selection was published,
// not that every record was rejected.
type FileEvidence struct {
	Path             string `json:"path"`
	Present          bool   `json:"present"`
	Bytes            int    `json:"bytes"`
	SHA256           string `json:"sha256,omitempty"`
	Integrity        string `json:"integrity"`
	ValidPrefixBytes int    `json:"valid_prefix_bytes"`
}

type AttemptView struct {
	RequestID        string        `json:"request_id"`
	PrayerID         spec.PrayerID `json:"prayer_id"`
	SelfID           spec.SelfID   `json:"self_id"`
	Disposition      string        `json:"disposition"`
	Revision         uint64        `json:"revision"`
	ProposalSaved    bool          `json:"proposal_saved"`
	InputHash        spec.Hash     `json:"input_hash,omitempty"`
	OutcomeEventID   spec.EventID  `json:"outcome_event_id,omitempty"`
	OutcomeType      string        `json:"outcome_type,omitempty"`
	ProviderEvidence string        `json:"provider_evidence"`
}

type PhaseView struct {
	PhaseID        string        `json:"phase_id"`
	Status         PhaseStatus   `json:"recorded_status"`
	Completion     bool          `json:"completion_acknowledged"`
	Correspondence bool          `json:"correspondence_valid"`
	Hold           HoldKind      `json:"hold,omitempty"`
	Offered        []AttemptView `json:"offered"`
}

type InspectionIssue struct {
	Component string `json:"component"`
	Code      string `json:"code"`
}

type PrivateEvidence struct {
	State       State                `json:"state"`
	History     []chronos.AionDecree `json:"history"`
	Attachments map[string][]byte    `json:"attachments"`
}

// Inspection separates stored facts from the strength of their verification.
// A verified prefix is not a completed phase or an authorization to resume.
type Inspection struct {
	Version              uint32            `json:"version"`
	RecordClasses        []string          `json:"record_classes"`
	Disposition          string            `json:"disposition"`
	Custody              string            `json:"custody"`
	RunID                spec.RunID        `json:"run_id,omitempty"`
	Scripture            spec.Hash         `json:"scripture,omitempty"`
	Revision             uint64            `json:"operational_revision"`
	Files                []FileEvidence    `json:"files"`
	StoredWorldPrefix    HistoryMark       `json:"stored_world_prefix"`
	WorldPrefixVerified  bool              `json:"world_prefix_verified"`
	OperationsConsistent bool              `json:"operations_consistent"`
	RecordedPhasesDone   bool              `json:"recorded_phases_done"`
	ConfiguredLimitDone  bool              `json:"configured_limit_done"`
	Phases               []PhaseView       `json:"phases"`
	Unknowns             []string          `json:"unknowns"`
	Issues               []InspectionIssue `json:"issues"`
	Private              *PrivateEvidence  `json:"private,omitempty"`
	ProviderEvidence     string            `json:"provider_evidence"`
	Services             *ServiceStatus    `json:"services,omitempty"`
	Work                 *WorkStatus       `json:"work,omitempty"`
	// RecoveryAdvice is local operator guidance, not a wire field.
	RecoveryAdvice string `json:"-"`
	// PopulationSummary reports only stored counts, never private material.
	// Like RecoveryAdvice it belongs to this reading, not the wire record.
	PopulationSummary string `json:"-"`
}

// InspectEvidence has no provider capability. It acquires quiescent custody,
// inspects bounded copies and releases custody without opening original journals
// for append. Existing OWNER is never treated as stale by a clock or PID lookup.
func InspectEvidence(ctx context.Context, directory string, binding InspectionBinding, access OperatorAccess) (Inspection, error) {
	return inspectEvidence(ctx, directory, binding, access, 0, inspectExclusive)
}

type inspectionMode uint8

const (
	inspectExclusive inspectionMode = iota
	inspectSnapshot
	inspectObservation
)

func inspectEvidence(ctx context.Context, directory string, binding InspectionBinding, access OperatorAccess, wait time.Duration, mode inspectionMode) (view Inspection, err error) {
	view = Inspection{Version: 1, RecordClasses: []string{"canonical-world", "host-operational", "diagnostic"}, Disposition: "unknown", Custody: "unacquired", Files: []FileEvidence{}, Phases: []PhaseView{}, Unknowns: []string{}, Issues: []InspectionIssue{}}
	view.ProviderEvidence = "unavailable-without-installation-adapter"
	if ctx == nil || (access.IncludePrivate && !access.TrustedOperator) {
		return view, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return view, err
	}
	info, err := os.Stat(directory)
	if err != nil || !info.IsDir() {
		view.Disposition = "missing"
		return view, ErrNotFound
	}
	var activation *fileActivation
	if mode == inspectObservation {
		err = checkUnowned(directory, info)
	} else {
		activation, err = acquireWithin(ctx, directory, wait)
	}
	if err != nil {
		if ctx.Err() != nil {
			return view, ctx.Err()
		}
		view.Custody, view.Disposition = "refused", "custody-refused"
		view.Unknowns = append(view.Unknowns, "live-or-unreconciled-owner")
		if mode == inspectObservation {
			return view, err
		}
		return view, ErrNotOwner
	}
	view.Custody = "exclusive-quiescent"
	if mode == inspectObservation {
		view.Custody = "unowned-copy"
	}
	defer func() {
		if activation != nil {
			err = errors.Join(err, activation.Close())
		}
		// Cancellation may also arrive during replay, a real hold or
		// cleanup. Preserve both causes without inventing a new hold.
		if stopped := ctx.Err(); stopped != nil && !errors.Is(err, stopped) {
			err = errors.Join(err, stopped)
		}
		if !view.OperationsConsistent || errors.Is(err, ErrNotOwner) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			view.RecoveryAdvice = ""
			view.PopulationSummary = ""
		}
	}()
	staging, err := os.MkdirTemp("", "origin-resident-inspection-")
	if err != nil {
		return view, err
	}
	defer os.RemoveAll(staging)
	originals := map[string][]byte{}
	absent := map[string]bool{}
	var observed []carrierCapture
	for _, name := range evidenceCarriers {
		var raw []byte
		var readErr error
		if mode == inspectObservation {
			c, err := readObservedCarrier(directory, name)
			if err != nil {
				return view, err
			}
			observed = append(observed, c)
			raw = c.bytes
			if !c.present {
				readErr = os.ErrNotExist
			}
		} else {
			raw, readErr = readBounded(filepath.Join(directory, name))
		}
		file := FileEvidence{Path: name, Integrity: "missing"}
		if readErr == nil {
			originals[name] = raw
			digest := sha256.Sum256(raw)
			file.Present, file.Bytes, file.SHA256 = true, len(raw), hex.EncodeToString(digest[:])
			file.Integrity = "unchecked"
			if err := os.WriteFile(filepath.Join(staging, name), raw, 0600); err != nil {
				return view, err
			}
		} else if errors.Is(readErr, os.ErrNotExist) {
			absent[name] = true
		} else {
			file.Integrity = "unreadable-or-over-limit"
			view.Issues = append(view.Issues, InspectionIssue{name, file.Integrity})
		}
		view.Files = append(view.Files, file)
	}
	recheck := func() {
		for name := range absent {
			if _, statErr := os.Stat(filepath.Join(directory, name)); !errors.Is(statErr, os.ErrNotExist) {
				view.OperationsConsistent, view.WorldPrefixVerified = false, false
				view.Disposition = "changed-during-inspection"
				err = errors.Join(err, ErrConflict)
			}
		}
		for name, original := range originals {
			current, readErr := readBounded(filepath.Join(directory, name))
			if readErr != nil || !bytes.Equal(current, original) {
				view.OperationsConsistent, view.WorldPrefixVerified = false, false
				view.Disposition = "changed-during-inspection"
				err = errors.Join(err, ErrConflict)
			}
		}
		err = errors.Join(err, activation.Check())
	}
	if mode == inspectObservation {
		// No custody: give the caller no evidence at all on drift, an
		// outstanding writer or a failed replay. The source stays unopened
		// for append. These checks never reserve the next turn.
		defer func() {
			if err == nil {
				err = checkUnowned(directory, info)
			}
			if err == nil {
				err = recheckEvidence(ctx, directory, observed, readObservedCarrier)
			}
			if err == nil {
				err = checkUnowned(directory, info)
			}
			if err != nil {
				view = Inspection{}
			}
		}()
	} else if mode == inspectSnapshot {
		// All subsequent inspection, including replay and any prefix search,
		// uses the owned bytes and staging directory only.
		recheck()
		err = errors.Join(err, activation.Close())
		activation = nil
		if err != nil {
			return view, err
		}
		view.Custody = "quiescent-snapshot"
	} else {
		defer recheck()
	}
	if len(originals["operations.jsonl"]) == 0 || len(originals["world.jsonl"]) == 0 {
		view.Disposition = "missing-or-empty"
		view.Unknowns = append(view.Unknowns, "installation-cut-unavailable")
		return view, ErrHeld
	}
	operationPath := filepath.Join(staging, "operations.jsonl")
	worldPath := filepath.Join(staging, "world.jsonl")
	var state State
	var failures [2]error
	for i := range failures {
		file := &view.Files[i]
		raw := originals[file.Path]
		if i == 0 {
			state, file.ValidPrefixBytes, failures[i] = inspectOperationPrefix(ctx, operationPath, raw)
		} else {
			file.ValidPrefixBytes, failures[i] = validInspectionPrefix(ctx, worldPath, raw, func() error {
				_, err := InspectJournal(worldPath)
				return err
			})
		}
		if failures[i] == nil {
			file.Integrity = "intact"
			continue
		}
		if errors.Is(failures[i], ErrHeld) {
			file.Integrity = "corrupt-or-incompatible"
			if len(raw) > 0 && raw[len(raw)-1] != '\n' {
				file.Integrity = "torn"
			}
			view.Issues = append(view.Issues, InspectionIssue{file.Path, file.Integrity})
		}
		if errors.Is(failures[i], errPrefixUnselected) {
			// A staged probe is not a cut. Only report physical evidence
			// until both carriers have a selected prefix.
			view.Unknowns = append(view.Unknowns, file.Path+":valid-prefix-undetermined")
			return view, errors.Join(failures[:]...)
		}
		if errors.Is(failures[i], context.Canceled) || errors.Is(failures[i], context.DeadlineExceeded) {
			// A completed read can establish a cut even if it was canceled
			// on return. Keep that evidence, but do not start more work.
			if file.ValidPrefixBytes == len(raw) {
				file.Integrity = "intact"
			}
			return view, errors.Join(failures[:]...)
		}
	}
	operationErr, worldErr := failures[0], failures[1]
	stone, _, cleanup, journalErr := inspectedJournal(worldPath)
	defer cleanup()
	history := []chronos.AionDecree{}
	if stone != nil {
		history = stone.Deeds()
	}
	view.StoredWorldPrefix = historyMark(history)
	view.RunID, view.Scripture, view.Revision = state.RunID, state.Scripture, state.Revision
	if journalErr != nil {
		// A failed reread of a selected staging copy is not new evidence
		// of damage to the original. Retain the cut and any prior rejection.
		view.Unknowns = append(view.Unknowns, "selected-prefix-read-failed")
		return view, errors.Join(operationErr, worldErr, journalErr)
	}
	if state.Revision == 0 {
		view.Disposition = "corrupt"
		return view, ErrHeld
	}
	compatible := validateConfig(state.Config) == nil && state.RunID == state.Config.RunID
	var replayed *kernel.Runtime
	digest, digestErr := spec.CanonicalDigest(state.Config)
	compatible = compatible && digestErr == nil && digest == state.ConfigDigest
	if binding.Hosted != nil {
		compatible = compatible && binding.Hosted.Realm() != nil && equalValue(state.Config, binding.Config) &&
			state.Scripture == binding.Hosted.Realm().ContentHash() &&
			validatePopulationDeclaration(state.Config, binding.Hosted.Realm().Realm()) == nil
	}
	if !compatible {
		view.Disposition = "incompatible"
		view.Issues = append(view.Issues, InspectionIssue{"binding", "pinned-binding-mismatch"})
	} else if binding.Hosted == nil {
		view.Unknowns = append(view.Unknowns, "world-replay-not-requested")
	} else if stone != nil {
		if err := ctx.Err(); err != nil {
			// Preserve proven carrier failures. Skipping replay alone is not a hold.
			if operationErr != nil || worldErr != nil {
				return view, errors.Join(err, operationErr, worldErr)
			}
			return view, err
		}
		var replayErr error
		replayed, replayErr = binding.Hosted.ResumeRuntime(state.RunID, state.Config.GenesisSelf, stone)
		view.WorldPrefixVerified = replayErr == nil
		if replayErr != nil {
			view.Issues = append(view.Issues, InspectionIssue{"world", "verification-replay-refused"})
		}
	}
	correspondence := completedInstallationHistory(state, history)
	view.OperationsConsistent = compatible && operationErr == nil && worldErr == nil && correspondence == nil && validateMemoryState(state) == nil
	attemptsValid := make([]bool, len(state.Phases))
	if replayed != nil {
		for phaseIndex, phase := range state.Phases {
			attemptsValid[phaseIndex] = true
			for _, record := range phase.Attempts {
				if _, restoreErr := resident.Restore(replayed, record, func(uint64, resident.Record) error { return ErrConflict }); restoreErr != nil {
					attemptsValid[phaseIndex] = false
					view.OperationsConsistent = false
					view.Issues = append(view.Issues, InspectionIssue{record.Request.RequestID, "saved-attempt-conflict"})
				}
			}
		}
	}
	if state.Services != nil {
		services, serviceErr := readServices(filepath.Join(staging, "services.jsonl"), *state.Services)
		if serviceErr == nil {
			serviceErr = reconcileServices(state, services.state, operationPath)
		}
		if serviceErr != nil {
			view.OperationsConsistent = false
			view.Issues = append(view.Issues, InspectionIssue{"services", "carrier-or-correspondence-conflict"})
		} else {
			status := owned(services.state)
			for index, entry := range status.Entries {
				if entry.Disposition != "acknowledged" {
					view.Unknowns = append(view.Unknowns, entry.Operation+":"+entry.Identity.RequestID+":"+entry.Disposition)
				}
				if !access.IncludePrivate {
					status.Entries[index].Result = nil
				}
			}
			view.Services = &status
			for _, index := range []int{3, 4} {
				view.Files[index].Integrity = "intact"
				view.Files[index].ValidPrefixBytes = view.Files[index].Bytes
			}
		}
	} else if !absent["services.jsonl"] || !absent["services.head"] {
		view.OperationsConsistent = false
		view.Issues = append(view.Issues, InspectionIssue{"services", "orphan-carrier"})
	}
	if state.WorkAuthority != nil {
		var workErr error
		if view.Services == nil {
			workErr = ErrConflict
		} else {
			view.Work, workErr = workServiceUsage(state, *view.Services)
		}
		if workErr == nil && replayed != nil {
			workErr = validateWorkRecovery(state, operationPath, replayed, binding.Hosted.Realm().Realm())
		}
		if workErr != nil {
			view.OperationsConsistent = false
			view.Issues = append(view.Issues, InspectionIssue{"work", "authority-or-reservation-conflict"})
		}
	}
	if !view.OperationsConsistent {
		view.Issues = append(view.Issues, InspectionIssue{"operations", "cut-correspondence-unproved"})
	}
	view.RecordedPhasesDone = len(state.Phases) > 0 && view.OperationsConsistent
	for phaseIndex, phase := range state.Phases {
		// A later held or damaged cut cannot erase an earlier independently
		// verified phase acknowledgement. Reuse the authoritative correspondence
		// reader on that exact declared prefix; never manufacture a completion.
		phaseConsistent := false
		if compatible && attemptsValid[phaseIndex] && phase.Completion != nil && phase.Completion.HistoryCount > 0 && phase.Completion.HistoryCount <= len(history) {
			if correspondence == nil && state.WorkAuthority == nil {
				// The fresh complete audit proved each eligible no-work prefix.
				phaseConsistent = true
			} else {
				// A failed full cut or projected work needs its own prefix audit.
				prefix := workHistoryPrefix(state, phaseIndex+1)
				phaseConsistent = completedHistory(prefix, history[:phase.Completion.HistoryCount]) == nil
			}
		}
		current := PhaseView{PhaseID: phase.Plan.PhaseID, Status: phase.Status, Completion: phase.Completion != nil, Correspondence: phaseConsistent, Offered: []AttemptView{}}
		if phase.Hold != nil {
			current.Hold = phase.Hold.Kind
		}
		for position, request := range phase.Plan.Requests {
			attempt := AttemptView{RequestID: request.RequestID, PrayerID: request.PrayerID, SelfID: request.SelfID, Disposition: "not-prepared", ProviderEvidence: "unavailable-without-installation-adapter"}
			if position < len(phase.Attempts) {
				record := phase.Attempts[position]
				attempt.Disposition, attempt.Revision = string(record.Phase), record.Revision
				attempt.ProposalSaved = record.Proposal != nil
				attempt.InputHash = record.InputHash
				if record.Phase == resident.PhaseProviderStarted {
					view.Unknowns = append(view.Unknowns, request.RequestID+":provider-outcome-unknown")
				}
			}
			if phase.Completion != nil && phaseConsistent {
				for _, outcome := range phase.Completion.Outcomes {
					if outcome.PrayerID == request.PrayerID {
						attempt.OutcomeType, attempt.OutcomeEventID = outcome.Type, outcome.EventID
					}
				}
			}
			current.Offered = append(current.Offered, attempt)
		}
		view.Phases = append(view.Phases, current)
		view.RecordedPhasesDone = view.RecordedPhasesDone && phase.Status == PhaseComplete
	}
	view.ConfiguredLimitDone = view.RecordedPhasesDone && len(state.Phases) == state.Config.PhaseLimit
	if view.OperationsConsistent {
		view.RecoveryAdvice = memoryAdvice(state, history)
		if binding.Hosted == nil && staticPopulation(state.Config.PopulationVersion) {
			view.PopulationSummary = storedPopulationSummary(state, history, view.RecoveryAdvice)
		}
	}
	if compatible {
		switch {
		case operationErr != nil || worldErr != nil:
			view.Disposition = "corrupt"
		case len(view.Unknowns) > 0:
			view.Disposition = "unknown"
		case !view.OperationsConsistent:
			view.Disposition = "partial-or-conflicting"
		case view.RecordedPhasesDone:
			view.Disposition = "complete-prefix"
		default:
			view.Disposition = "pending-or-held"
		}
	}
	if access.IncludePrivate {
		attachments := map[string][]byte{}
		if raw, present := originals["calls.jsonl"]; present {
			attachments["calls.jsonl"] = raw
		}
		private := PrivateEvidence{State: state, History: history, Attachments: attachments}
		raw, encodeErr := json.Marshal(private)
		if encodeErr != nil || len(raw) > maximumDeltaStateBytes {
			view.Issues = append(view.Issues, InspectionIssue{"private", "projection-over-limit"})
			return view, ErrHeld
		}
		view.Private = &private
	}
	if !compatible || !view.OperationsConsistent || !view.WorldPrefixVerified || len(view.Unknowns) > 0 {
		return view, ErrHeld
	}
	return view, ctx.Err()
}

// errPrefixUnselected distinguishes an unfinished search from a selected
// prefix of length zero. The staging file must not be consumed in this case.
var errPrefixUnselected = errors.New("resident supervision: no prefix selected")

// The bounded, owned operations bytes already fix the physical extent. Walk
// them once in journal order, with the same reader as Open: a failed record
// invalidates every extension even when later lines would be valid alone.
func inspectOperationPrefix(ctx context.Context, path string, raw []byte) (state State, size int, err error) {
	defer func() {
		if stopped := ctx.Err(); stopped != nil && !errors.Is(err, stopped) {
			err = errors.Join(err, stopped)
		}
	}()
	state, _, length, original := replayOperations(nil, false, func(apply func([]byte) error) (int64, error) {
		for rest := raw; len(rest) > 0; {
			consumed := int64(len(raw) - len(rest))
			if err := ctx.Err(); err != nil {
				return consumed, err
			}
			line, next, complete := bytes.Cut(rest, []byte{'\n'})
			if !complete {
				return consumed, fmt.Errorf("%w: operational journal has a torn tail; bytes preserved", ErrHeld)
			}
			if err := apply(line); err != nil {
				return consumed, err
			}
			rest = next
		}
		return int64(len(raw)), nil
	})
	if original == nil {
		return state, int(length), nil
	}
	torn := len(raw) > 0 && raw[len(raw)-1] != '\n'
	if !inspectionRecordRejection(original) {
		if torn {
			return State{}, 0, errors.Join(errPrefixUnselected, rejectedInspectionTail(ErrHeld), original)
		}
		return State{}, 0, errors.Join(errPrefixUnselected, original)
	}
	// The ordinary reader reports a torn physical tail before any record
	// rejection. Preserve that classification without extending the cut.
	rejection := rejectedInspectionTail(original)
	if torn {
		rejection = rejectedInspectionTail(ErrHeld)
	}
	if stopped := ctx.Err(); stopped != nil {
		return State{}, 0, errors.Join(errPrefixUnselected, rejection, stopped)
	}
	if err := os.WriteFile(path, raw[:length], 0600); err != nil {
		return State{}, 0, errors.Join(errPrefixUnselected, rejection, err)
	}
	return state, int(length), rejection
}

func inspectionRecordRejection(err error) bool {
	return errors.Is(err, ErrHeld) || errors.Is(err, ErrConflict) || errors.Is(err, ErrInvalid)
}

func rejectedInspectionTail(original error) error {
	rejected := fmt.Errorf("%w: original record tail is not admissible", ErrHeld)
	if errors.Is(original, ErrHeld) {
		return rejected
	}
	return errors.Join(rejected, original)
}

// Find the longest valid complete-line prefix using the existing readers.
// A bad record invalidates every extension, so binary search needs logarithmic
// full-reader passes; no second journal/seal implementation is introduced.
func validInspectionPrefix(ctx context.Context, path string, raw []byte, validate func() error) (size int, err error) {
	// A validator can finish selecting a prefix just as cancellation arrives.
	// Keep both facts; an unfinished probe still returns no selected bytes.
	defer func() {
		select {
		case <-ctx.Done():
			if stopped := ctx.Err(); !errors.Is(err, stopped) {
				err = errors.Join(err, stopped)
			}
		default:
		}
	}()
	original := validate()
	if original == nil {
		return len(raw), nil
	}
	// Only a record rejection permits a shorter-prefix search. An I/O
	// failure says nothing about the validity of this or a later record.
	if !inspectionRecordRejection(original) {
		return 0, errors.Join(errPrefixUnselected, original)
	}
	rejected := rejectedInspectionTail(original)
	unfinished := func(cause error) (int, error) {
		return 0, errors.Join(errPrefixUnselected, rejected, cause)
	}
	ends := []int{0}
	for position, value := range raw {
		if value == '\n' {
			ends = append(ends, position+1)
		}
	}
	low, high := 0, len(ends)
	triedTail := false
	for low+1 < high {
		if err := ctx.Err(); err != nil {
			return unfinished(err)
		}
		middle := low + (high-low)/2
		// Once half the input passes, try the last proper whole-line
		// prefix. Only a successful read proves the cut. On a rejected
		// probe resume the ordinary search; never publish a trial state.
		tail := false
		if !triedTail && low > 0 && high == len(ends) && high-middle > 2 {
			triedTail = true
			last := high - 1
			if ends[last] == len(raw) {
				last--
			}
			// If last is valid, the ordinary search still needs at least
			// three reads (high-middle > 2), each reaching middle. Don't
			// bet more than that byte budget on an unusually wide suffix.
			if ends[last] <= 3*ends[middle] {
				middle, tail = last, true
			}
		}
		if err := os.WriteFile(path, raw[:ends[middle]], 0600); err != nil {
			return unfinished(err)
		}
		if err := validate(); err == nil {
			if tail {
				return ends[middle], rejected
			}
			low = middle
		} else if !inspectionRecordRejection(err) {
			return unfinished(err)
		} else if !tail {
			high = middle
		}
	}
	if err := os.WriteFile(path, raw[:ends[low]], 0600); err != nil {
		return unfinished(err)
	}
	return ends[low], rejected
}
