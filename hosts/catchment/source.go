package catchment

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
	rules "github.com/origin-realm/origin/worldpack/catchment"
)

// DecisionSource is a caller-selected adapter for one not-yet-started decision.
// ID and Version are provenance labels, not part of the resident's input.
type DecisionSource struct {
	ID      string
	Version string
	Oracle  oracle.Oracle
}

// VerifiedCut distinguishes replayed history from the host's checked source
// declarations. Zero bindings means no source provenance was established.
type VerifiedCut struct {
	RunResult
	SourceBindings int
}

// ContinueUntil uses the original policy and stops before preparing end.
// Use a closed, isolated history; it does not reset or skip saved decisions.
func ContinueUntil(ctx context.Context, root string, end spec.WorldMoment, report io.Writer) (RunResult, error) {
	if end < 1 || end > MomentBudget {
		return RunResult{}, fmt.Errorf("catchment: exclusive endpoint must be in 1..%d", MomentBudget)
	}
	plan, err := rules.DefaultPlan(legacyRain)
	if err != nil {
		return RunResult{}, err
	}
	return continueTo(ctx, root, false, nil, report, plan, end, nil)
}

// VerifyCut cold-replays a closed, clean cut and verifies its explicit memory.
// It neither constructs an oracle nor treats a queued acknowledgement as a result.
func VerifyCut(root string, completed spec.WorldMoment) (VerifiedCut, error) {
	if completed > MomentBudget {
		return VerifiedCut{}, fmt.Errorf("catchment: completed moments must be in 0..%d", MomentBudget)
	}
	plan, err := rules.DefaultPlan(legacyRain)
	if err != nil {
		return VerifiedCut{}, err
	}
	return verifyThrough(root, plan, &completed)
}

// AdvanceWithSource proposes and commits exactly one new action at expected.
// It refuses any existing attempt at that moment, even if it never submitted.
// The caller must not duplicate work on another copy to escape a refusal.
func AdvanceWithSource(ctx context.Context, root string, expected spec.WorldMoment, source DecisionSource) (RunResult, error) {
	if expected >= MomentBudget {
		return RunResult{}, fmt.Errorf("catchment: next moment must be in 0..%d", MomentBudget-1)
	}
	if source.Oracle == nil || !validSourceLabel(source.ID) || !validSourceLabel(source.Version) {
		return RunResult{}, errors.New("catchment: source identity and version must be nonblank single lines of at most 128 bytes, and an oracle is required")
	}
	verified, err := VerifyCut(root, expected)
	if err != nil {
		return RunResult{}, err
	}
	cut, err := sourceCutFor(verified.History, verified.Memory)
	if err != nil {
		return RunResult{}, err
	}
	plan, err := rules.DefaultPlan(legacyRain)
	if err != nil {
		return RunResult{}, err
	}
	return continueTo(ctx, root, false, nil, nil, plan, expected+1, &sourceTurn{source: source, cut: cut})
}

type sourceCut struct{ history, memory spec.Hash }

func sourceCutFor(history []chronos.AionDecree, memory Memory) (sourceCut, error) {
	historyDigest, err := spec.CanonicalDigest(history)
	if err != nil {
		return sourceCut{}, err
	}
	memoryDigest, err := spec.CanonicalDigest(memory)
	return sourceCut{history: historyDigest, memory: memoryDigest}, err
}

type sourceTurn struct {
	source DecisionSource
	cut    sourceCut
}

func (turn sourceTurn) checkCut(history []chronos.AionDecree, memory Memory) error {
	current, err := sourceCutFor(history, memory)
	if err != nil {
		return err
	}
	if current != turn.cut {
		return errors.New("catchment: history or memory changed after source preflight; no source was called")
	}
	return nil
}

func sourcePath(root string, moment spec.WorldMoment) string {
	return filepath.Join(root, fmt.Sprintf("source-%03d.json", moment))
}

func requireUnusedSource(root string, moment spec.WorldMoment) error {
	path := sourcePath(root, moment)
	for _, name := range []string{path, path + ".sha256"} {
		if _, err := os.Lstat(name); err == nil {
			return fmt.Errorf("catchment: source custody already exists for moment %d without its attempt: %w; preserve the files, do not reissue it", moment, resident.ErrUnknown)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func refuseSourceChange(saved resident.Record) error {
	switch saved.Phase {
	case resident.PhaseProviderStarted, resident.PhaseSubmissionStarted, resident.PhaseSubmitted:
		return fmt.Errorf("catchment: %s has %s custody: %w; preserve and inspect this attempt, do not reissue it", saved.Request.RequestID, saved.Phase, resident.ErrUnknown)
	default:
		return fmt.Errorf("catchment: %s already has a %s attempt; existing attempts are not reassigned", saved.Request.RequestID, saved.Phase)
	}
}

type sourceBinding struct {
	SourceID       string             `json:"source_id"`
	SourceVersion  string             `json:"source_version"`
	RequestID      string             `json:"request_id"`
	Run            spec.RunID         `json:"run"`
	Scripture      spec.Hash          `json:"scripture"`
	Resident       spec.SelfID        `json:"resident"`
	Incarnation    spec.IncarnationID `json:"incarnation"`
	MindEpoch      spec.MindEpochID   `json:"mind_epoch"`
	Moment         spec.WorldMoment   `json:"moment"`
	HistoryDigest  spec.Hash          `json:"history_digest"`
	MemoryDigest   spec.Hash          `json:"memory_digest"`
	InputHash      spec.Hash          `json:"input_hash"`
	PetitionDigest spec.Hash          `json:"petition_digest"`
}

func (turn sourceTurn) propose(ctx context.Context, root string, attempt *resident.Attempt) error {
	binding, err := bindSource(attempt, turn.cut, turn.source.ID, turn.source.Version)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(binding)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	path := sourcePath(root, binding.Moment)
	if err := writeSourceFile(path, raw); err != nil {
		return err
	}
	if err := writeSourceFile(path+".sha256", sourcePin(raw)); err != nil {
		return err
	}
	_, err = attempt.Propose(ctx, turn.source.Oracle)
	return err
}

func bindSource(attempt *resident.Attempt, cut sourceCut, id, version string) (sourceBinding, error) {
	petition, err := attempt.PreparedPetition()
	if err != nil {
		return sourceBinding{}, err
	}
	petitionJSON, err := json.Marshal(petition)
	if err != nil {
		return sourceBinding{}, err
	}
	record := attempt.Snapshot()
	return sourceBinding{
		SourceID: id, SourceVersion: version, RequestID: record.Request.RequestID,
		Run: record.RunID, Scripture: record.Scripture, Resident: record.Request.SelfID,
		Incarnation: record.Request.IncarnationID, MindEpoch: record.Request.MindEpochID,
		Moment: record.ExpectedMoment, HistoryDigest: cut.history, MemoryDigest: cut.memory,
		InputHash: record.InputHash, PetitionDigest: spec.Hash(fmt.Sprintf("sha256:%x", sha256.Sum256(petitionJSON))),
	}, nil
}

func (binding sourceBinding) verify(attempt *resident.Attempt, history []chronos.AionDecree, memory Memory) error {
	cut, err := sourceCutFor(history, memory)
	if err != nil {
		return err
	}
	want, err := bindSource(attempt, cut, binding.SourceID, binding.SourceVersion)
	if err != nil {
		return err
	}
	if binding != want {
		return errors.New("recorded source is not bound to the reconstructed history, memory, input, and petition")
	}
	return nil
}

func sourcePin(raw []byte) []byte { return fmt.Appendf(nil, "%x\n", sha256.Sum256(raw)) }

func writeSourceFile(path string, raw []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(raw)
	return errors.Join(err, file.Sync(), file.Close())
}

func readSourceBindings(root string, completed spec.WorldMoment) (map[spec.WorldMoment]sourceBinding, error) {
	bindings := make(map[spec.WorldMoment]sourceBinding)
	for moment := spec.WorldMoment(0); moment < MomentBudget; moment++ {
		if moment == completed {
			continue // The caller handles the open attempt separately.
		}
		binding, present, err := readSourceBinding(root, moment)
		if err != nil {
			return nil, err
		}
		if present {
			if moment > completed {
				return nil, fmt.Errorf("catchment: source custody at unplayed future moment %d: %w", moment, resident.ErrUnknown)
			}
			bindings[moment] = binding
		}
	}
	return bindings, nil
}

func readSourceBinding(root string, moment spec.WorldMoment) (sourceBinding, bool, error) {
	path := sourcePath(root, moment)
	raw, hasBinding, err := readSourceFile(path)
	if err != nil {
		return sourceBinding{}, false, err
	}
	pin, hasPin, err := readSourceFile(path + ".sha256")
	if err != nil {
		return sourceBinding{}, false, err
	}
	if !hasBinding && !hasPin {
		return sourceBinding{}, false, nil
	}
	if !hasBinding || !hasPin || !bytes.Equal(pin, sourcePin(raw)) {
		return sourceBinding{}, false, fmt.Errorf("catchment: missing or changed source custody at moment %d: %w", moment, resident.ErrUnknown)
	}
	var binding sourceBinding
	if err := json.Unmarshal(raw, &binding); err != nil {
		return sourceBinding{}, false, fmt.Errorf("catchment: invalid source custody at moment %d: %w", moment, err)
	}
	canonical, err := json.Marshal(binding)
	if err != nil || !bytes.Equal(append(canonical, '\n'), raw) || binding.Moment != moment ||
		!validSourceLabel(binding.SourceID) || !validSourceLabel(binding.SourceVersion) {
		return sourceBinding{}, false, fmt.Errorf("catchment: invalid source identity or record at moment %d", moment)
	}
	return binding, true, nil
}

func validSourceLabel(label string) bool {
	return len(label) <= 128 && strings.TrimSpace(label) != "" && !strings.ContainsAny(label, "\r\n\x00")
}

func readSourceFile(path string) ([]byte, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() || info.Size() > 4096 {
		return nil, false, fmt.Errorf("catchment: source evidence is not a bounded regular file: %s", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	raw, err := io.ReadAll(io.LimitReader(file, 4097))
	if err = errors.Join(err, file.Close()); err != nil || len(raw) > 4096 {
		return nil, false, errors.Join(err, fmt.Errorf("catchment: could not read bounded source evidence: %s", path))
	}
	return raw, true, nil
}
