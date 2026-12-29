package runauthority

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	custodyName      = "authority.owner"
	controlName      = "authority.v1.jsonl"
	controlVersion   = "origin.run.authority/1"
	maxControlRecord = 4 << 20
)

var errControlAmbiguous = errors.New("run authority: control stream needs inspection")
var errStaleEpoch = errors.New("run authority: writer epoch no longer current")

type runBirth struct {
	Principal    string           `json:"principal"`
	Realm        string           `json:"realm"`
	Resident     string           `json:"resident"`
	Request      json.RawMessage  `json:"request"`
	PinsAttested bool             `json:"pins_attested,omitempty"`
	Budget       *AdmissionBudget `json:"admission_budget,omitempty"`
}

type storedAdmission struct {
	ID       string           `json:"id"`
	Moment   uint64           `json:"moment"`
	Eligible bool             `json:"eligible"`
	Data     json.RawMessage  `json:"data"`
	Charge   *admissionCharge `json:"charge,omitempty"`
}

type storedFreeze struct {
	Moment   uint64          `json:"moment"`
	Epoch    uint64          `json:"epoch"`
	Expect   json.RawMessage `json:"expect"`
	Admitted []string        `json:"admitted"`
}

type storedFrozen struct {
	NativeID string          `json:"native_id"`
	BridgeID string          `json:"bridge_id"`
	Data     json.RawMessage `json:"data"`
	Refused  []string        `json:"refused"`
}

type storedFreezeDisposition struct {
	Request spec.Hash              `json:"request_digest"`
	Prior   bridge.Anchor          `json:"prior"`
	Refused []kernel.MomentRefusal `json:"refused"`
}

type storedCut struct {
	BridgeID string          `json:"bridge_id"`
	Data     json.RawMessage `json:"data"`
	nativeID spec.Hash
	moment   uint64
	admitted []string
	refused  []string
	previous *storedCut
	freeze   *storedFreeze
	frozen   *storedFrozen
}

type controlRecord struct {
	Version     string                   `json:"v"`
	Previous    string                   `json:"previous"`
	Kind        string                   `json:"kind"`
	Birth       *runBirth                `json:"birth,omitempty"`
	Epoch       *uint64                  `json:"epoch,omitempty"`
	Admission   *storedAdmission         `json:"admission,omitempty"`
	Freeze      *storedFreeze            `json:"freeze,omitempty"`
	Frozen      *storedFrozen            `json:"frozen,omitempty"`
	Disposition *storedFreezeDisposition `json:"disposition,omitempty"`
	Cut         *storedCut               `json:"cut,omitempty"`
}

type controlState struct {
	birth             *runBirth
	epoch             uint64
	admissions        map[string]storedAdmission
	admissionUsage    map[string]admissionUsage
	budgetRun         bridge.RunRef
	byMoment          map[uint64][]string
	receivers         map[bridge.Digest]bridge.Digest
	freeze            *storedFreeze
	frozen            *storedFrozen
	lastCut           *storedCut
	lastMoment        uint64
	hasSettledEffects bool // derived from the accepted settled prefix
	cuts              map[string]storedCut
	outcomes          map[string]string
	preflightRefusals map[string]bridge.Anchor
	lastDigest        string
}

func (state *controlState) apply(record controlRecord) error {
	present := 0
	for _, field := range []bool{
		record.Birth != nil, record.Epoch != nil, record.Admission != nil,
		record.Freeze != nil, record.Frozen != nil, record.Disposition != nil, record.Cut != nil,
	} {
		if field {
			present++
		}
	}
	if present != 1 || (state.birth == nil && record.Kind != "create") {
		return errors.New("authority control record has no unique legal body")
	}

	switch record.Kind {
	case "create":
		if record.Birth == nil || state.birth != nil {
			return errors.New("authority run already has an identity")
		}
		if err := state.initializeBudget(record.Birth); err != nil {
			return err
		}
		state.birth = record.Birth
		state.admissions = make(map[string]storedAdmission)
		state.byMoment = make(map[uint64][]string)
		state.receivers = make(map[bridge.Digest]bridge.Digest)
		state.cuts = make(map[string]storedCut)
		state.outcomes = make(map[string]string)
		state.preflightRefusals = make(map[string]bridge.Anchor)
	case "epoch":
		if record.Epoch == nil || state.epoch == math.MaxUint64 || *record.Epoch != state.epoch+1 {
			return errStaleEpoch
		}
		state.epoch = *record.Epoch
	case "admit":
		item := record.Admission
		if item == nil || item.ID == "" || len(item.Data) == 0 {
			return errors.New("authority admission record is missing its binding")
		}
		if _, exists := state.admissions[item.ID]; exists {
			return errors.New("authority admission identity already exists")
		}
		var accepted admissionRecord
		if err := json.Unmarshal(item.Data, &accepted); err != nil {
			return err
		}
		for _, requirement := range accepted.Dependencies {
			if receiver, exists := state.receivers[requirement.ID]; exists && receiver != requirement.ReceiverID {
				return fmt.Errorf("%w: effect already names a different durable receiver", bridge.ErrConflict)
			}
		}
		if err := state.verifyAdmissionCharge(item, accepted); err != nil {
			return err
		}
		for _, requirement := range accepted.Dependencies {
			state.receivers[requirement.ID] = requirement.ReceiverID
		}
		state.admissions[item.ID] = *item
		state.addAdmissionCharge(item)
		if item.Eligible {
			state.byMoment[item.Moment] = append(state.byMoment[item.Moment], item.ID)
		}
	case "freeze-request":
		freeze := record.Freeze
		if freeze == nil || freeze.Epoch == 0 || freeze.Epoch != state.epoch ||
			state.freeze != nil || (state.lastCut != nil && freeze.Moment <= state.lastMoment) {
			return errors.New("authority freeze request is not the next plan")
		}
		if !slices.Equal(state.byMoment[freeze.Moment], freeze.Admitted) {
			return errors.New("authority freeze omits admitted work")
		}
		state.freeze = freeze
	case "frozen":
		frozen := record.Frozen
		if frozen == nil || frozen.NativeID == "" || frozen.BridgeID == "" ||
			state.freeze == nil || state.frozen != nil {
			return errors.New("authority frozen plan has no unique pending request")
		}
		admitted := make(map[string]bool, len(state.freeze.Admitted))
		for _, id := range state.freeze.Admitted {
			admitted[id] = true
		}
		for _, id := range frozen.Refused {
			if !admitted[id] {
				return errors.New("frozen refusal does not name a unique admitted input")
			}
			delete(admitted, id)
		}
		state.frozen = frozen
	case "verified-empty", "verified-capacity":
		disposition := record.Disposition
		if disposition == nil || state.freeze == nil || state.frozen != nil || disposition.Prior.Validate() != nil {
			return errors.New("freeze disposition lacks a complete pending request")
		}
		requestSeal, err := spec.CanonicalDigest(state.freeze)
		if err != nil || disposition.Request != requestSeal {
			return errors.New("freeze disposition names a different freeze request")
		}
		req, err := bridge.UnmarshalRequest(state.freeze.Expect)
		expected, ok := req.(bridge.FreezeRequest)
		if err != nil || !ok || expected.PreviousRoot != disposition.Prior.PrefixRoot ||
			expected.Moment != bridge.NewCounter(state.freeze.Moment) {
			return errors.New("freeze disposition names a different native prior")
		}
		if record.Kind == "verified-capacity" {
			if len(disposition.Refused) != 0 {
				return errors.New("capacity disposition cannot adjudicate any input")
			}
			// Retain each original admission and release the unopened
			// batch so the operator can submit less work at this moment.
			for _, id := range state.freeze.Admitted {
				state.preflightRefusals[id] = disposition.Prior
			}
			state.releaseAdmissionCharges(state.freeze.Admitted)
			delete(state.byMoment, state.freeze.Moment)
			state.freeze = nil
			break
		}
		if len(disposition.Refused) != len(state.freeze.Admitted) {
			return errors.New("empty disposition does not account for every admitted input")
		}
		admitted := make(map[string]bool, len(state.freeze.Admitted))
		for _, id := range state.freeze.Admitted {
			admitted[id] = true
		}
		for _, refusal := range disposition.Refused {
			id := string(refusal.IntentID)
			if !admitted[id] || refusal.Reason == "" {
				return errors.New("empty disposition lacks an exact static refusal")
			}
			delete(admitted, id)
		}
		for _, refusal := range disposition.Refused {
			state.preflightRefusals[string(refusal.IntentID)] = disposition.Prior
		}
		state.releaseAdmissionCharges(state.freeze.Admitted)
		delete(state.byMoment, state.freeze.Moment)
		state.freeze = nil
	case "settled":
		cut := record.Cut
		if cut == nil || state.frozen == nil || cut.BridgeID != state.frozen.BridgeID {
			return errors.New("authority settlement names a different plan")
		}
		var issued issuedCut
		if err := json.Unmarshal(cut.Data, &issued); err != nil {
			return err
		}
		if issued.Cut.Anchor == nil || issued.Cut.Anchor.Validate() != nil ||
			len(issued.Intents) != len(state.freeze.Admitted) {
			return errors.New("authority cut cannot establish all admitted outcomes")
		}
		admitted := make(map[string]bool, len(state.freeze.Admitted))
		refused := make(map[string]bool, len(state.frozen.Refused))
		for _, id := range state.freeze.Admitted {
			admitted[id] = true
		}
		for _, id := range state.frozen.Refused {
			refused[id] = true
		}
		for _, verdict := range issued.Intents {
			if !admitted[verdict.ID] || !verdict.valid() ||
				(verdict.Status == bridge.AdmissionRefused) != refused[verdict.ID] {
				return errors.New("authority outcome does not bind its frozen input")
			}
			delete(admitted, verdict.ID)
		}
		for _, verdict := range issued.Intents {
			state.outcomes[verdict.ID] = cut.BridgeID
		}
		bound := *cut
		bound.nativeID = spec.Hash(state.frozen.NativeID)
		bound.moment = state.freeze.Moment
		bound.admitted = state.freeze.Admitted
		bound.refused = state.frozen.Refused
		bound.previous = state.lastCut
		bound.freeze = state.freeze
		bound.frozen = state.frozen
		state.cuts[cut.BridgeID] = bound
		state.lastCut = &bound
		state.lastMoment = state.freeze.Moment
		state.hasSettledEffects = state.hasSettledEffects || len(issued.Cut.Effects) != 0 || len(issued.Drive.Effects) != 0
		state.releaseAdmissionCharges(state.freeze.Admitted)
		delete(state.byMoment, state.lastMoment)
		state.freeze = nil
		state.frozen = nil
	default:
		return errors.New("unknown authority control record kind")
	}
	return nil
}

type ownedControl struct {
	// Custody is the existing native Chronos ownership mechanism. Its empty
	// file is never replaced or written. The authority file changes only
	// while both this resource and the corresponding run mutex are held.
	custody     *chronos.Ledger
	file        *os.File
	state       controlState
	fault       error
	synchronize func(*os.File) error
}

func isOwned(err error) bool { return errors.Is(err, chronos.ErrJournalOwned) }

func openControl(dir string, create bool, synchronize func(*os.File) error) (_ *ownedControl, retErr error) {
	custodyPath := filepath.Join(dir, custodyName)
	if !create {
		if _, err := os.Lstat(custodyPath); err != nil {
			return nil, err
		}
	}
	owner, err := chronos.NewPersistentLedger(custodyPath)
	if err != nil {
		return nil, err
	}
	control := &ownedControl{custody: owner, synchronize: synchronize}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, control.close())
		}
	}()

	flags := os.O_RDWR | os.O_APPEND
	if create {
		flags |= os.O_CREATE
	}
	control.file, err = os.OpenFile(filepath.Join(dir, controlName), flags, 0600)
	if err != nil {
		return nil, err
	}
	control.state, err = readSyncedControl(control.file, synchronize)
	if err != nil {
		return nil, err
	}
	return control, nil
}

func inspectControl(dir string, synchronize func(*os.File) error, inspect func(controlState) error) error {
	return chronos.WithJournalReadOwnership(filepath.Join(dir, custodyName), func() (retErr error) {
		// Some platforms require a write-capable descriptor for Sync. Under
		// the read guard this path never creates or writes control bytes.
		file, err := os.OpenFile(filepath.Join(dir, controlName), os.O_RDWR, 0)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, file.Close()) }()
		state, err := readSyncedControl(file, synchronize)
		if err != nil {
			return err
		}
		return inspect(state)
	})
}

func readSyncedControl(file *os.File, synchronize func(*os.File) error) (controlState, error) {
	state, err := readControl(file)
	if err != nil {
		return controlState{}, heldUnknown(err)
	}
	// A complete line may be visible after a previous flush failed. Do not
	// expose its effects as durable until this owned descriptor syncs.
	if err := synchronize(file); err != nil {
		return controlState{}, heldUnknown(errors.Join(errControlAmbiguous, err))
	}
	return state, nil
}

func readControl(file io.Reader) (controlState, error) {
	reader := bufio.NewReaderSize(file, 64<<10)
	var state controlState
	var record []byte
	for {
		chunk, err := reader.ReadSlice('\n')
		if len(record)+len(chunk) > maxControlRecord {
			return controlState{}, fmt.Errorf("%w: oversized authority record", errControlAmbiguous)
		}
		record = append(record, chunk...)
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF) && len(record) == 0:
			return state, nil
		case err != nil:
			return controlState{}, errors.Join(errControlAmbiguous, err)
		}
		var value controlRecord
		if err := json.Unmarshal(record, &value); err != nil {
			return controlState{}, errors.Join(errControlAmbiguous, err)
		}
		canonical, err := json.Marshal(value)
		if err != nil || !bytes.Equal(record[:len(record)-1], canonical) ||
			value.Version != controlVersion || value.Previous != state.lastDigest {
			return controlState{}, fmt.Errorf("%w: malformed or unlinked authority record", errControlAmbiguous)
		}
		if err := state.apply(value); err != nil {
			return controlState{}, errors.Join(errControlAmbiguous, err)
		}
		state.lastDigest = recordDigest(record)
		record = record[:0]
	}
}

func recordDigest(record []byte) string {
	digest := sha256.Sum256(record)
	return hex.EncodeToString(digest[:])
}

func (control *ownedControl) append(record controlRecord) error {
	if control.fault != nil {
		return control.fault
	}
	record.Version = controlVersion
	record.Previous = control.state.lastDigest
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if len(raw) > maxControlRecord {
		return fmt.Errorf("authority record exceeds %d bytes", maxControlRecord)
	}
	// apply checks the transition before it mutates state. If persistence is
	// uncertain after that point, this owner may neither write nor read back
	// its in-memory projection as if it had settled.
	if err := control.state.apply(record); err != nil {
		return err
	}
	n, err := control.file.Write(raw)
	if err == nil && n != len(raw) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = control.synchronize(control.file)
	}
	if err != nil {
		control.fault = heldUnknown(errors.Join(errControlAmbiguous, err))
		return control.fault
	}
	control.state.lastDigest = recordDigest(raw)
	return nil
}

func (control *ownedControl) advanceEpoch(expected uint64) (uint64, error) {
	if control.fault != nil {
		return 0, control.fault
	}
	if expected != control.state.epoch || expected == math.MaxUint64 {
		return 0, errStaleEpoch
	}
	next := expected + 1
	if err := control.append(controlRecord{Kind: "epoch", Epoch: &next}); err != nil {
		return 0, err
	}
	return next, nil
}

func (control *ownedControl) close() error {
	var fileErr error
	if control.file != nil {
		fileErr = control.file.Close()
	}
	return errors.Join(fileErr, control.custody.Release())
}
