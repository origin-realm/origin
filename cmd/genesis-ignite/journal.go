package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"context"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	bookName      = "ignite-ledger.jsonl"
	journalFormat = "genesis-ignite/offline-v1"
)

var errLedgerFormat = errors.New("not a native genesis-ignite offline-v1 ledger; older ledgers are not accepted")

// The native offline-v1 record tags remain stable across policy versions.
type entry struct {
	Kind   string        `json:"kind"`
	At     time.Time     `json:"at"`
	Start  *firstLight   `json:"start,omitempty"`
	Rule   *ruleDecision `json:"rule,omitempty"`
	Hour   *worldHour    `json:"hour,omitempty"`
	Stop   string        `json:"stop,omitempty"`
	Learn  *walkerStart  `json:"chao_learn,omitempty"`
	Choice *walkerChoice `json:"chao_choice,omitempty"`
}

type firstLight struct {
	Format string          `json:"format"`
	Pin    spec.Hash       `json:"worldpackage_pin"`
	Deeds  json.RawMessage `json:"deeds"`
}

type ruleDecision struct {
	ID     spec.PrayerID    `json:"prayer_id"`
	Seat   spec.SelfID      `json:"seat"`
	Moment spec.WorldMoment `json:"moment"`
	Input  spec.Hash        `json:"resident_input_hash"`
}

type pendingDecision struct {
	seat   spec.SelfID
	input  spec.Hash
	action spec.VerbID
}

type worldHour struct {
	Moment      spec.WorldMoment `json:"moment"`
	Prayers     []spec.Prayer    `json:"resident_prayers"`
	Deeds       json.RawMessage  `json:"deeds"`
	ReplayEvery uint64           `json:"replay_every,omitempty"`
	Lesson      *walkerLesson    `json:"chao_lesson,omitempty"`
}

func (h worldHour) period() uint64 {
	if h.ReplayEvery == 0 {
		return 50 // Reserved default for records without an explicit period.
	}
	return h.ReplayEvery
}

type recap struct {
	Hours []hourView
	Said  *walkerSaid
}

type journal struct {
	file     *os.File
	digest   hash.Hash
	size     int64
	world    *kernel.Runtime
	realm    *genesis.SummonedRealm
	pack     []byte
	pending  map[spec.PrayerID]pendingDecision // only the uncommitted hour
	started  bool
	ioFailed bool

	steps, deeds    uint64
	actions, denied uint64
	firstDenial     outcome
	lastEvent       spec.EventID
	window          []hourView
	recap           recap
	offline         uint64
	checked         uint64
	lastEvery       uint64
	tide            *coveTide
	study           *walkerStudy
	said            *walkerSaid // for the unfinished ten-hour block
}

// Count from the last proof, not from genesis: switching intervals closes
// the old partial block before any hours can be settled under the new one.
func (j *journal) needsReplay(checked, every uint64) bool {
	return j.steps > checked && (j.steps-checked >= every || j.lastEvery != every)
}

func openJournal(dir string, writable bool) (*journal, error) {
	tide := &coveTide{}
	world, realm, pack, err := makeWorldWithTide(tide)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, bookName)
	var file *os.File
	if writable {
		file, err = os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0600)
	} else {
		file, err = os.Open(path)
	}
	if err != nil {
		return nil, err
	}
	book := &journal{file: file, digest: sha256.New(), world: world, realm: realm, pack: pack, tide: tide, pending: make(map[spec.PrayerID]pendingDecision)}
	if err := book.read(dir); err != nil {
		file.Close()
		return nil, err
	}
	return book, nil
}

func (j *journal) read(dir string) error {
	var anchor proof
	data, err := os.ReadFile(filepath.Join(dir, proofName))
	if err == nil {
		if json.Unmarshal(data, &anchor) != nil || anchor.Hours == 0 || anchor.Bytes <= 0 || anchor.Process <= 0 || anchor.At.IsZero() {
			return errors.New("cannot read the previous replay checkpoint")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	info, err := j.file.Stat()
	if err != nil {
		return err
	}
	// A read-only replay inspects a fixed prefix even with a live writer.
	reader := bufio.NewReader(io.LimitReader(j.file, info.Size()))
	for line := 1; ; line++ {
		raw, err := reader.ReadBytes('\n')
		if err == io.EOF {
			if len(raw) > 0 || j.size != info.Size() {
				return errors.New("ledger ends with an incomplete record; left existing records untouched")
			}
			if j.checked != anchor.Hours {
				return errors.New("ledger is missing its checked prefix")
			}
			return nil
		}
		if err != nil {
			return err
		}
		var e entry
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&e); err != nil {
			if line == 1 {
				return errors.Join(errLedgerFormat, err)
			}
			return fmt.Errorf("cannot decode ledger line %d: %w", line, err)
		}
		if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
			return fmt.Errorf("extra content on ledger line %d", line)
		}
		if line == 1 && (e.Start == nil || e.Start.Format != journalFormat) {
			return errLedgerFormat
		}
		// A missing/rolled-back proof is not an interrupted gate if the
		// writer has already entered the next block. Use the recorded period.
		if e.Kind == "hour" && e.Hour != nil && j.needsReplay(anchor.Hours, e.Hour.period()) {
			return errors.New("missing previous replay receipt")
		}
		if err := j.fold(e, nil); err != nil {
			return fmt.Errorf("ledger line %d does not match: %w", line, err)
		}
		j.record(raw)
		if j.size == anchor.Bytes {
			if j.summary() != anchor.summary {
				return errors.New("checked ledger prefix changed")
			}
			j.checked = anchor.Hours
		}
	}
}

func (j *journal) record(raw []byte) {
	j.digest.Write(raw)
	j.size += int64(len(raw))
}

func (j *journal) append(e entry, liveDeeds []chronos.AionDecree) error {
	if j.ioFailed {
		return errors.New("previous ledger write is unconfirmed; did not append")
	}
	e.At = time.Now()
	if err := j.fold(e, liveDeeds); err != nil {
		return err
	}
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if _, err := j.file.Write(data); err != nil {
		j.ioFailed = true
		return err
	}
	if err := j.file.Sync(); err != nil {
		j.ioFailed = true
		return err
	}
	j.record(data)
	return nil
}

func (j *journal) begin() error {
	if j.started {
		return nil
	}
	if _, err := j.world.Begin(); err != nil {
		return err
	}
	deeds := j.world.History()
	raw, err := json.Marshal(deeds)
	if err != nil {
		return err
	}
	return j.append(entry{Kind: "genesis", Start: &firstLight{journalFormat, j.world.Scripture(), raw}}, deeds)
}

func (j *journal) settleHour(moment spec.WorldMoment, prayers []spec.Prayer, every uint64) error {
	if err := j.validatePrayers(prayers); err != nil {
		return err
	}
	deeds, err := j.world.ProcessMoment(moment, prayers)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(deeds)
	if err != nil {
		return err
	}
	err = j.append(entry{Kind: "hour", Hour: &worldHour{Moment: moment, Prayers: prayers, Deeds: raw, ReplayEvery: every}}, deeds)
	if err != nil {
		// The runtime is ahead of the last durable hour. Reopen to recover.
		j.ioFailed = true
	}
	return err
}

func (j *journal) fold(e entry, deeds []chronos.AionDecree) error {
	if e.Kind == "genesis" {
		return j.foldGenesis(e.Start, deeds)
	}
	if !j.started {
		return errors.New("ledger lacks a genesis record")
	}
	switch e.Kind {
	case "chao-learn":
		return j.foldWalkerStart(e.Learn)
	case "chao-choice":
		return j.foldWalkerChoice(e.Choice)
	case "offline":
		d := e.Rule
		if d == nil || d.Input == "" || d.Moment != spec.WorldMoment(j.steps) ||
			(d.Seat != walkerSeat && d.Seat != keeperSeat) || d.ID != prayerID(d.Moment, d.Seat) {
			return errors.New("invalid fixed-rule resident input")
		}
		if j.study != nil && d.Seat == walkerSeat {
			return errors.New("Walker is learning; a fixed-rule action cannot replace his observed decision")
		}
		if _, exists := j.pending[d.ID]; exists {
			return errors.New("duplicate fixed-rule action")
		}
		j.pending[d.ID] = pendingDecision{seat: d.Seat, input: d.Input, action: rule(d.Seat, d.Moment)}
		j.offline++
	case "hour":
		return j.foldHour(e.Hour, deeds)
	case "stop":
		if e.Stop == "" {
			return errors.New("missing stop reason")
		}
	default:
		return fmt.Errorf("unknown ledger record %q", e.Kind)
	}
	return nil
}

func (j *journal) foldGenesis(start *firstLight, deeds []chronos.AionDecree) error {
	if start == nil || start.Format != journalFormat {
		return errLedgerFormat
	}
	if j.started || start.Pin != j.world.Scripture() {
		return errors.New("world pack does not match the genesis record")
	}
	if deeds == nil {
		if _, err := j.world.Begin(); err != nil {
			return err
		}
		deeds = j.world.History()
	}
	if err := matchDeeds(deeds, start.Deeds); err != nil {
		return err
	}
	j.started = true
	j.deeds = uint64(len(deeds))
	j.lastEvent = deeds[len(deeds)-1].Event.EventID
	return nil
}

func (j *journal) validatePrayers(prayers []spec.Prayer) error {
	seats := j.realm.Realm().Genesis.Residents
	if len(prayers) != len(seats) || len(j.pending) != len(seats) {
		return errors.New("missing or extra resident decisions or actions for this hour")
	}
	seen := make(map[spec.PrayerID]bool, len(prayers))
	for _, p := range prayers {
		d, found := j.pending[p.IntentID]
		if !found || d.action != p.VerbID || p.SelfID == nil || *p.SelfID != d.seat || seen[p.IntentID] {
			return errors.New("resident action does not match its recorded decision")
		}
		seen[p.IntentID] = true
	}
	return nil
}

// During replay, build the prayers again through the same resident boundary.
// Checking the action name alone would not check the frozen input or targets.
func (j *journal) replayPrayers(hour *worldHour) ([]spec.Prayer, error) {
	ctx := context.Background()
	channel := kernel.NewSubmissionChannel(j.world)
	for _, seat := range j.realm.Realm().Genesis.Residents {
		request, err := requestFor(j.world, seat, hour.Moment, j.denied == 0)
		if err != nil {
			return nil, err
		}
		attempt, err := resident.New(j.world, request, func(uint64, resident.Record) error { return nil })
		if err != nil {
			return nil, err
		}
		decision := j.pending[request.PrayerID]
		if attempt.Snapshot().InputHash != decision.input {
			return nil, errors.New("frozen resident input does not match replay")
		}
		provider := seatOracle{ask: func(context.Context, *oracle.Petition) (string, error) {
			return string(decision.action), nil
		}}
		if _, err := attempt.Propose(ctx, provider); err != nil {
			return nil, err
		}
		if _, err := attempt.Submit(ctx, channel); err != nil {
			return nil, err
		}
	}
	computed := channel.Drain(hour.Moment)
	if err := matchJSON(computed, hour.Prayers); err != nil {
		return nil, fmt.Errorf("resident submission does not match replay: %w", err)
	}
	return computed, nil
}

func (j *journal) foldHour(hour *worldHour, deeds []chronos.AionDecree) error {
	if hour == nil || hour.Moment != spec.WorldMoment(j.steps) {
		return errors.New("nonsequential world hour")
	}
	if err := j.validatePrayers(hour.Prayers); err != nil {
		return err
	}
	live := deeds != nil
	if j.study == nil && hour.Lesson != nil || j.study != nil && j.study.choice == nil {
		return errors.New("world hour lacks Walker's decision or memory activation")
	}
	if deeds == nil {
		prayers, err := j.replayPrayers(hour)
		if err != nil {
			return err
		}
		deeds, err = j.world.ProcessMoment(hour.Moment, prayers)
		if err != nil {
			return err
		}
	}
	if err := matchDeeds(deeds, hour.Deeds); err != nil {
		return err
	}
	outcomes, err := outcomesOf(deeds)
	if err != nil {
		return err
	}
	if len(outcomes) != len(hour.Prayers) {
		return errors.New("not all resident actions have kernel outcomes")
	}
	depth, err := j.world.Behold("causeway.water-mm")
	if err != nil {
		return err
	}
	j.steps++
	j.lastEvery = hour.period()
	j.deeds += uint64(len(deeds))
	j.lastEvent = deeds[len(deeds)-1].Event.EventID
	j.actions += uint64(len(outcomes))
	for _, result := range outcomes {
		if result.Reason != "" {
			j.denied++
			if j.denied == 1 {
				j.firstDenial = result
			}
		}
	}
	mm, err := strconv.Atoi(fmt.Sprint(depth.Value))
	if err != nil {
		return err
	}
	row := hourView{Step: j.steps, Depth: mm}
	for _, result := range outcomes {
		action := string(result.Verb)
		if result.Reason != "" {
			action = "denied"
		}
		if result.Seat == walkerSeat {
			row.Walker = action
			if j.study != nil {
				lesson, err := j.learnWalker(result, mm, j.steps)
				if err != nil {
					return err
				}
				if live {
					hour.Lesson = &lesson
				} else if hour.Lesson == nil || *hour.Lesson != lesson {
					return errors.New("recomputed lesson does not match this hour")
				}
				j.noteWatch(mm)
			}
		} else {
			row.NetKeeper = action
		}
	}
	if j.study != nil && row.Walker == "" {
		return errors.New("world hour lacks Walker's outcome")
	}
	j.window = append(j.window, row)
	if j.steps%10 == 0 {
		j.recap = recap{j.window, j.said}
		j.window, j.said = nil, nil
	}
	clear(j.pending)
	return nil
}

func matchDeeds(deeds []chronos.AionDecree, recorded json.RawMessage) error {
	if len(deeds) == 0 {
		return errors.New("no kernel events to replay")
	}
	computed, err := json.Marshal(deeds)
	if err != nil {
		return err
	}
	if !bytes.Equal(computed, recorded) {
		return fmt.Errorf("%d recomputed kernel events differ from the ledger (computed %x, recorded %x)", len(deeds),
			sha256.Sum256(computed), sha256.Sum256(recorded))
	}
	return nil
}

func matchJSON(computed, recorded any) error {
	got, err := json.Marshal(computed)
	if err != nil {
		return err
	}
	want, err := json.Marshal(recorded)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return errors.New("different JSON values")
	}
	return nil
}
