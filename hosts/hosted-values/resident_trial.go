package hostedvalues

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	KeeperIncarnation spec.IncarnationID = "incarnation.tidewatch.keeper"
	KeeperMind        spec.MindEpochID   = "mind.tidewatch.keeper"
	TrialMoments                         = 8
	SavedMoment       spec.WorldMoment   = 5
)

func TrialChoices() []string {
	return []string{"sample-a", "sample-b", "attack", "attack", "sample-c", "sample-b", "sample-a", "sample-c"}
}

// ResidentRequest offers only host-authored actions; resident.New supplies the
// current authorized Percept and never obtains provider input through Behold.
func ResidentRequest(moment spec.WorldMoment) resident.Request {
	return resident.Request{
		RequestID: fmt.Sprintf("hosted-values-%02d", moment),
		PrayerID:  spec.PrayerID(fmt.Sprintf("resident-sample-%02d", moment)),
		SelfID:    Keeper, IncarnationID: KeeperIncarnation, MindEpochID: KeeperMind,
		Instruction: "Choose one offered sample operation.",
		Choices: []resident.Choice{
			residentChoice("sample-a", 3, [3]uint8{1, 2, 3}, "set"),
			residentChoice("sample-b", 5, [3]uint8{4, 5, 6}, "set"),
			residentChoice("sample-c", 7, [3]uint8{7, 8, 9}, "set"),
			residentChoice("attack", 11, [3]uint8{10, 11, 12}, "unbalanced"),
		},
	}
}

func residentChoice(id string, atoms uint64, color [3]uint8, mode string) resident.Choice {
	payload, err := json.Marshal(map[string]any{"atoms": AtomJSON(atoms), "color": color, "mode": mode})
	if err != nil {
		panic(err)
	}
	return resident.Choice{ID: id, Description: "Apply the fixed " + id + " sample.", VerbID: "set-samples", Payload: payload}
}

type ScriptedOracle struct {
	seal         sync.Mutex
	answers      []string
	calls        int
	observations []json.RawMessage
}

func NewScriptedOracle(answers ...string) *ScriptedOracle {
	return &ScriptedOracle{answers: append([]string(nil), answers...)}
}

func (*ScriptedOracle) Name() string                  { return "hosted-values-scripted" }
func (*ScriptedOracle) Awaken(context.Context) error  { return nil }
func (*ScriptedOracle) Silence(context.Context) error { return nil }
func (provider *ScriptedOracle) Calls() int {
	provider.seal.Lock()
	defer provider.seal.Unlock()
	return provider.calls
}
func (provider *ScriptedOracle) Observations() []json.RawMessage {
	provider.seal.Lock()
	defer provider.seal.Unlock()
	result := make([]json.RawMessage, len(provider.observations))
	for index := range result {
		result[index] = append(json.RawMessage(nil), provider.observations[index]...)
	}
	return result
}
func (provider *ScriptedOracle) Commune(_ context.Context, petition *oracle.Petition) (*oracle.Revelation, error) {
	provider.seal.Lock()
	defer provider.seal.Unlock()
	if petition == nil || len(petition.Dialogue) != 2 {
		return nil, errors.New("hosted-values: malformed resident petition")
	}
	var document struct {
		Percept spec.Percept `json:"percept"`
	}
	if err := json.Unmarshal([]byte(petition.Dialogue[1].Content), &document); err != nil {
		return nil, fmt.Errorf("hosted-values: decode resident petition: %w", err)
	}
	if err := ValidateTypedObservation(document.Percept.Observation); err != nil {
		return nil, err
	}
	provider.observations = append(provider.observations, append(json.RawMessage(nil), document.Percept.Observation...))
	provider.calls++
	if provider.calls > len(provider.answers) {
		return nil, errors.New("hosted-values: scripted provider has no next answer")
	}
	return &oracle.Revelation{Content: provider.answers[provider.calls-1]}, nil
}
func (provider *ScriptedOracle) CommuneStream(ctx context.Context, petition *oracle.Petition) (<-chan oracle.Fragment, error) {
	stream := make(chan oracle.Fragment, 1)
	revelation, err := provider.Commune(ctx, petition)
	if err != nil {
		stream <- oracle.Fragment{Err: err}
	} else {
		stream <- oracle.Fragment{Content: revelation.Content, Done: true}
	}
	close(stream)
	return stream, nil
}

func ValidateTypedObservation(raw json.RawMessage) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return fmt.Errorf("hosted-values: decode percept: %w", err)
	}
	if len(fields) != 3 {
		return fmt.Errorf("hosted-values: percept has %d fields", len(fields))
	}
	if _, err := ParseAtoms(fields["atoms"]); err != nil {
		return fmt.Errorf("hosted-values: percept atoms: %w", err)
	}
	if _, err := ParseRGB(fields["color"]); err != nil {
		return fmt.Errorf("hosted-values: percept color: %w", err)
	}
	var counter int64
	if err := json.Unmarshal(fields["counter"], &counter); err != nil {
		return fmt.Errorf("hosted-values: percept counter: %w", err)
	}
	return nil
}

type TrialState struct {
	Counter int64           `json:"counter"`
	Atoms   json.RawMessage `json:"atoms"`
	Color   json.RawMessage `json:"color"`
}

func ReadTrialState(runtime *kernel.Runtime) (TrialState, error) {
	state := TrialState{}
	for _, field := range []struct {
		path string
		to   *json.RawMessage
	}{{AtomsPath, &state.Atoms}, {ColorPath, &state.Color}} {
		fact, err := runtime.Behold(field.path)
		if err != nil {
			return TrialState{}, err
		}
		raw, err := spec.CanonicalBytes(fact.Value)
		if err != nil {
			return TrialState{}, err
		}
		*field.to = raw
	}
	fact, err := runtime.Behold(CounterPath)
	if err != nil {
		return TrialState{}, err
	}
	raw, err := spec.CanonicalBytes(fact.Value)
	if err != nil {
		return TrialState{}, err
	}
	if err := json.Unmarshal(raw, &state.Counter); err != nil {
		return TrialState{}, err
	}
	return state, nil
}

type TrialRuntime struct {
	*kernel.Runtime
	stone *chronos.Ledger
}

func OpenTrialRuntime(journal string, resume bool) (*TrialRuntime, error) {
	if resume {
		if err := closedTrialJournal(journal); err != nil {
			return nil, err
		}
	}
	aion, err := Summon(Readers())
	if err != nil {
		return nil, err
	}
	stone, err := chronos.OpenPersistentAionLedger(journal, aion)
	if err != nil {
		return nil, err
	}
	var runtime *kernel.Runtime
	if resume {
		runtime, err = kernel.ResumeRuntime(aion, Run, Keeper, Bindings(), stone)
	} else {
		runtime, err = kernel.NewRuntimeOnStone(aion, Run, Keeper, Bindings(), stone)
		if err == nil {
			_, err = runtime.Begin()
		}
	}
	if err != nil {
		_ = stone.Release()
		return nil, err
	}
	return &TrialRuntime{Runtime: runtime, stone: stone}, nil
}

func (runtime *TrialRuntime) Close() error { return runtime.stone.Release() }

type MemoryCheckpoint struct {
	Revision uint64
	Record   resident.Record
}

func (checkpoint *MemoryCheckpoint) Save(expected uint64, next resident.Record) error {
	if expected != checkpoint.Revision || next.Revision != expected+1 {
		return errors.New("hosted-values: checkpoint revision conflict")
	}
	checkpoint.Revision = next.Revision
	checkpoint.Record = next
	return nil
}

type AttemptLog struct {
	path     string
	revision uint64
	latest   resident.Record
}

func OpenAttemptLog(path string, create bool) (*AttemptLog, error) {
	raw, err := os.ReadFile(path)
	if create {
		if err == nil {
			return nil, errors.New("hosted-values: save refuses existing attempt journal")
		}
		if !os.IsNotExist(err) {
			return nil, err
		}
		return &AttemptLog{path: path}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		return nil, errors.New("hosted-values: attempt journal is empty or torn")
	}
	log := &AttemptLog{path: path}
	for index, line := range bytes.Split(raw[:len(raw)-1], []byte{'\n'}) {
		var record resident.Record
		decoder := json.NewDecoder(bytes.NewReader(line))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&record); err != nil {
			return nil, fmt.Errorf("hosted-values: attempt line %d: %w", index+1, err)
		}
		if err := expectEnd(decoder); err != nil || record.Revision != uint64(index+1) {
			return nil, fmt.Errorf("hosted-values: attempt line %d is not the next complete revision", index+1)
		}
		log.revision, log.latest = record.Revision, record
	}
	return log, nil
}

func (log *AttemptLog) Latest() resident.Record { return log.latest }
func (log *AttemptLog) Save(expected uint64, next resident.Record) error {
	if expected != log.revision || next.Revision != expected+1 {
		return errors.New("hosted-values: attempt checkpoint revision conflict")
	}
	line, err := json.Marshal(next)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	file, err := os.OpenFile(log.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(line)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return fmt.Errorf("hosted-values: attempt persistence uncertain: %w", err)
	}
	log.revision, log.latest = next.Revision, next
	return nil
}

func expectEnd(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("extra JSON value")
	}
	return nil
}

func ExecuteChoice(ctx context.Context, runtime *kernel.Runtime, save resident.Checkpoint, provider *ScriptedOracle) (string, resident.Record, error) {
	moment, err := runtime.NextMoment()
	if err != nil {
		return "", resident.Record{}, err
	}
	attempt, err := resident.New(runtime, ResidentRequest(moment), save)
	if err != nil {
		return "", resident.Record{}, err
	}
	result, err := attempt.Propose(ctx, provider)
	if err != nil {
		return "", result.Record, err
	}
	return SubmitSaved(ctx, runtime, attempt)
}

func SubmitSaved(ctx context.Context, runtime *kernel.Runtime, attempt *resident.Attempt) (string, resident.Record, error) {
	channel := kernel.NewSubmissionChannel(runtime)
	queued, err := attempt.Submit(ctx, channel)
	if err != nil {
		return "", queued.Record, err
	}
	if queued.Record.Receipt == nil || queued.Record.Receipt.State != "pending" {
		return "", queued.Record, errors.New("hosted-values: submission was not a pending queue acknowledgement")
	}
	if outcomeExists(runtime.History(), queued.Record.Request.PrayerID) {
		return "", queued.Record, errors.New("hosted-values: queue acknowledgement masqueraded as a kernel outcome")
	}
	prayers := channel.Drain(queued.Record.ExpectedMoment)
	if len(prayers) != 1 {
		return "", queued.Record, fmt.Errorf("hosted-values: drained %d prayers", len(prayers))
	}
	if _, err := runtime.ProcessMoment(queued.Record.ExpectedMoment, prayers); err != nil {
		return "", queued.Record, err
	}
	return outcomeType(runtime.History(), queued.Record.Request.PrayerID), queued.Record, nil
}

func outcomeExists(history []chronos.AionDecree, prayerID spec.PrayerID) bool {
	return outcomeType(history, prayerID) != ""
}

func outcomeType(history []chronos.AionDecree, prayerID spec.PrayerID) string {
	for _, deed := range history {
		if deed.Event.Type != "granted" && deed.Event.Type != "denied" {
			continue
		}
		var payload struct {
			Prayer spec.Prayer `json:"prayer"`
		}
		if json.Unmarshal(deed.Event.Payload, &payload) == nil && payload.Prayer.IntentID == prayerID {
			return deed.Event.Type
		}
	}
	return ""
}

func TrialDigest(runtime *kernel.Runtime) (history spec.Hash, state spec.Hash, deeds int, err error) {
	historyBytes, err := spec.CanonicalBytes(runtime.History())
	if err != nil {
		return "", "", 0, err
	}
	stateBytes, stateHash, err := runtime.Checkpoint()
	if err != nil {
		return "", "", 0, err
	}
	if spec.DigestOf(stateBytes) != stateHash {
		return "", "", 0, errors.New("hosted-values: checkpoint state hash differs")
	}
	return spec.DigestOf(historyBytes), stateHash, len(runtime.History()), nil
}

// VerifyTrial reconstructs the complete run with only world bindings. There is
// no provider parameter or provider factory on this verification path.
func VerifyTrial(journal string) (history spec.Hash, state spec.Hash, deeds int, facts TrialState, err error) {
	if err := closedTrialJournal(journal); err != nil {
		return "", "", 0, TrialState{}, err
	}
	aion, err := Summon(Readers())
	if err != nil {
		return "", "", 0, TrialState{}, err
	}
	stone, err := chronos.OpenPersistentAionLedger(journal, aion)
	if err != nil {
		return "", "", 0, TrialState{}, err
	}
	defer func() { err = errors.Join(err, stone.Release()) }()
	fresh, err := kernel.NewRuntime(aion, Run, Keeper, Bindings())
	if err != nil {
		return "", "", 0, TrialState{}, err
	}
	proof, err := stone.Verify(fresh, aion.GenesisCheckpoint())
	if err != nil {
		return "", "", 0, TrialState{}, err
	}
	if !proof.Verified() {
		return "", "", 0, TrialState{}, proof.Divergence
	}
	if len(fresh.History()) != 1+2*TrialMoments {
		return "", "", 0, TrialState{}, fmt.Errorf("hosted-values: verified deeds=%d want=%d", len(fresh.History()), 1+2*TrialMoments)
	}
	for moment := spec.WorldMoment(0); moment < TrialMoments; moment++ {
		if outcomeType(fresh.History(), ResidentRequest(moment).PrayerID) == "" {
			return "", "", 0, TrialState{}, fmt.Errorf("hosted-values: verified moment %d has no exact outcome", moment)
		}
	}
	history, state, deeds, err = TrialDigest(fresh)
	if err != nil {
		return "", "", 0, TrialState{}, err
	}
	facts, err = ReadTrialState(fresh)
	return history, state, deeds, facts, err
}

// PreflightTrialPaths checks this single-writer fixture before any journal open.
// Parents must already exist; symlink leaves and case-folded aliases are refused.
func PreflightTrialPaths(journal, attempt string, create bool) error {
	paths := []string{journal}
	if attempt != "" {
		paths = append(paths, attempt)
	}
	var resolved []string
	var existing []os.FileInfo
	for _, path := range paths {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		parent, err := filepath.EvalSymlinks(filepath.Dir(absolute))
		if err != nil {
			return fmt.Errorf("hosted-values: journal parent must exist: %w", err)
		}
		identity := filepath.Join(parent, filepath.Base(absolute))
		info, err := os.Lstat(absolute)
		if create {
			if err == nil || !os.IsNotExist(err) {
				return fmt.Errorf("hosted-values: output already exists or is inaccessible: %s", path)
			}
		} else if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("hosted-values: input must be an existing regular file: %s", path)
		}
		for index, prior := range resolved {
			if strings.EqualFold(identity, prior) || (info != nil && existing[index] != nil && os.SameFile(info, existing[index])) {
				return errors.New("hosted-values: world and attempt journals must be distinct")
			}
		}
		resolved = append(resolved, identity)
		existing = append(existing, info)
	}
	return nil
}

func closedTrialJournal(path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("hosted-values: world journal must be an existing regular file")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		return errors.New("hosted-values: world journal is empty or torn")
	}
	for _, line := range bytes.Split(raw[:len(raw)-1], []byte{'\n'}) {
		if !json.Valid(line) {
			return errors.New("hosted-values: world journal has an incomplete or malformed record")
		}
	}
	return nil
}
