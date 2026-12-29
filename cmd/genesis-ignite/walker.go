package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/origin-realm/origin/nous/memory"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	policyRules  = "rules"
	policyMemory = "memory"

	walkerLegacyVersion   = 1
	walkerAdaptiveVersion = 2
	walkerEpochVersion    = 3
)

type walkerStart struct {
	Version int              `json:"version"`
	From    spec.WorldMoment `json:"first_moment"`
	ID      string           `json:"world_id"`
	Tide    tideCurve        `json:"test_tide"`
}

type walkerSight struct {
	Moment spec.WorldMoment `json:"moment"`
	Depth  int              `json:"tide_mm"`
	Place  string           `json:"place"`
	Nets   int              `json:"nets_mended"`
	Lesson string           `json:"lesson"`
}

type walkerChoice struct {
	Sight  walkerSight           `json:"sight"`
	Input  spec.Hash             `json:"resident_input_hash"`
	Source string                `json:"source"`
	Action spec.VerbID           `json:"action"`
	Policy *walkerAdaptivePolicy `json:"adaptive_policy,omitempty"`
}

type walkerLesson struct {
	Outcome    string `json:"outcome"`
	Epoch      int    `json:"epoch"`
	Age        int    `json:"age"`
	Witnesses  int    `json:"witnesses,omitempty"`
	Probe      bool   `json:"probe_attempted,omitempty"`
	Revised    bool   `json:"revised_crossing_attempted,omitempty"`
	EpochProbe bool   `json:"epoch_probe_attempted,omitempty"`
}

type walkerStudy struct {
	start    walkerStart
	memory   *memory.Recollection
	denied   map[int]bool
	adaptive *walkerAdaptiveStudy
	epoch    *walkerEpochStudy
	choice   *walkerChoice
	view     *walkerView
	saidOn   string // the world day whose line is already in a recap
}

// walkerSaid is the one moment Walker tells about in a ten-hour note. It is
// rebuilt from the ledger and never written into it or into the view.
type walkerSaid struct {
	at    time.Time
	depth int
}

// noteWatch keeps the first hour of a world day in which Walker stopped to
// look at the water, at most one per note. A day already told stays quiet.
func (j *journal) noteWatch(depth int) {
	at := firstHour.Add(time.Duration(j.steps) * time.Hour) // the time the table shows
	if day := at.Format(time.DateOnly); j.said == nil && j.study.view.Watching && day != j.study.saidOn {
		j.said, j.study.saidOn = &walkerSaid{at, depth}, day
	}
}

func (s walkerSaid) line() string {
	return fmt.Sprintf("> Walker: %s, I stopped to watch the causeway. %d mm. Last time I could not cross at this depth, so I will wait.", s.at.Format("01-02 15:04"), s.depth)
}

func (j *journal) startWalker(curve tideCurve) error {
	return j.startWalkerVersion(curve, walkerAdaptiveVersion)
}

func (j *journal) startWalkerVersion(curve tideCurve, version int) error {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return err
	}
	start := walkerStart{Version: version, From: spec.WorldMoment(j.steps), ID: hex.EncodeToString(id[:]), Tide: curve}
	return j.append(entry{Kind: "chao-learn", Learn: &start}, nil)
}

func (j *journal) foldWalkerStart(start *walkerStart) error {
	if j.study != nil || start == nil ||
		(start.Version != walkerLegacyVersion && start.Version != walkerAdaptiveVersion && start.Version != walkerEpochVersion) ||
		start.From != spec.WorldMoment(j.steps) || len(j.pending) != 0 {
		return errors.New("Walker can begin learning only at a whole-hour boundary")
	}
	id, err := hex.DecodeString(start.ID)
	if err != nil || len(id) != 16 {
		return errors.New("Walker's memory is missing the experiment ID")
	}
	t := start.Tide
	if t != (tideCurve{}) && (j.steps != 0 || t.Period < 4 || t.Period > 100 ||
		t.Low < 0 || t.High > walkerMaxDepth || t.Low >= t.High) {
		return errors.New("the test tide needs valid depths and period at genesis")
	}
	j.tide.curve = t
	j.study = &walkerStudy{start: *start}
	if start.Version == walkerLegacyVersion {
		j.study.memory = memory.NewRecollection()
		j.study.denied = make(map[int]bool)
	} else {
		j.study.adaptive = newWalkerAdaptiveStudy()
		if start.Version == walkerEpochVersion {
			j.study.epoch = newWalkerEpochStudy()
		}
	}
	return nil
}

func (s walkerSight) features() []memory.Feature {
	side := memory.Feature(2)
	if s.Place == "islet" {
		side = 3
	}
	return []memory.Feature{1, side, memory.Feature(10 + s.Depth/50)}
}

func (j *journal) walkerSight() (walkerSight, error) {
	seat := j.realm.Realm().Genesis.Residents[0]
	if seat.SelfID != walkerSeat {
		return walkerSight{}, errors.New("Walker's observation seat is missing")
	}
	moment, delivery, err := resident.LatestDelivery(j.world, resident.Request{
		SelfID: seat.SelfID, IncarnationID: seat.IncarnationID, MindEpochID: seat.MindEpochID,
	})
	if err != nil {
		return walkerSight{}, err
	}
	var sight walkerSight
	if err := json.Unmarshal(delivery.Percept.Observation, &sight); err != nil {
		return walkerSight{}, err
	}
	sight.Moment = moment
	// The driver acts before resident prayers. Show its current water
	// reading, not the previous delivery's tide or a future forecast.
	sight.Depth = j.tide.depth(moment)
	sight.Lesson = walkerUncertain
	if j.study.adaptive != nil {
		_, policy := j.walkerFallback(sight)
		sight.Lesson = policy.lesson()
		return sight, nil
	}
	harmful, decisive := j.study.memory.Verdict(sight.features())
	if decisive && harmful && j.study.denied[sight.Depth] {
		sight.Lesson = "I tried this depth before and could not cross."
	} else if decisive && !harmful {
		sight.Lesson = "I have crossed at similar depths."
	}
	return sight, nil
}

func (j *journal) fallback(sight walkerSight) spec.VerbID {
	action, _ := j.walkerFallback(sight)
	return action
}

func (j *journal) walkerFallback(sight walkerSight) (spec.VerbID, *walkerAdaptivePolicy) {
	if j.study.adaptive != nil {
		policy := j.study.adaptive.consult(sight.Depth)
		if j.study.epoch != nil && policy.fallback() == "wait" {
			policy.EpochProbe = j.study.epoch.canProbe(sight.Depth)
		}
		return policy.fallback(), &policy
	}
	harmful, decisive := j.study.memory.Verdict(sight.features())
	// A coarse memory alone could conflate, for example, 200 and 201 mm.
	// Only avoid an exact depth where Walker has actually tried and failed.
	if decisive && harmful && j.study.denied[sight.Depth] {
		return "wait", nil
	}
	return "cross", nil
}

func (j *journal) foldWalkerChoice(choice *walkerChoice) error {
	if j.study == nil || j.study.choice != nil || choice == nil || choice.Input == "" {
		return errors.New("Walker's decision is duplicated or missing its input or memory activation")
	}
	sight, err := j.walkerSight()
	if err != nil {
		return err
	}
	if sight != choice.Sight {
		return errors.New("Walker's observation or lesson does not match replay")
	}
	expected, policy := j.walkerFallback(sight)
	if (choice.Policy == nil) != (policy == nil) || (policy != nil && *choice.Policy != *policy) {
		return errors.New("Walker's adaptive policy does not match replay")
	}
	if expected != choice.Action || choice.Source != policyMemory {
		return errors.New("Walker's choice does not match memory")
	}
	id := prayerID(sight.Moment, walkerSeat)
	if _, ok := j.pending[id]; ok {
		return errors.New("Walker already has a decision for this hour")
	}
	j.pending[id] = pendingDecision{seat: walkerSeat, input: choice.Input, action: choice.Action}
	j.study.choice = choice
	return nil
}

func (j *journal) learnWalker(result outcome, depth int, step uint64) (walkerLesson, error) {
	s := j.study
	if s.choice == nil || s.choice.Sight.Depth != depth || s.choice.Action != result.Verb {
		return walkerLesson{}, errors.New("settled depth or action differs from Walker's decision")
	}
	lesson := walkerLesson{Outcome: "not-tried"}
	if s.memory != nil {
		s.memory.Behold()
	}
	if s.epoch != nil {
		s.epoch.recollection.Behold()
		if result.Verb == "wait" {
			s.epoch.waited(depth)
		}
	}
	if result.Verb == "cross" {
		denied := result.Reason != ""
		if s.adaptive != nil {
			lesson.Probe = s.choice.Policy.Probe
			lesson.Revised = s.choice.Policy.Revised
			lesson.EpochProbe = s.choice.Policy.EpochProbe
			retry := lesson.Probe || lesson.Revised
			if s.epoch != nil && s.epoch.witness(s.choice.Sight, denied, lesson.EpochProbe) {
				witnesses := s.adaptive.witnesses
				s.adaptive = newWalkerAdaptiveStudy()
				s.adaptive.witnesses = witnesses
				retry = false
			}
			s.adaptive.witness(depth, denied, retry)
		} else {
			features := s.choice.Sight.features()
			if s.memory.Falsified(features, denied) {
				s.memory.Succeed()
				clear(s.denied)
			}
			s.memory.Witness(features, denied)
			s.denied[depth] = denied
		}
		lesson.Outcome = "crossed"
		if denied {
			lesson.Outcome = "refused"
		}
	}
	if s.adaptive != nil {
		lesson.Age = int(step - uint64(s.start.From))
		lesson.Witnesses = s.adaptive.witnesses
		if s.epoch != nil {
			lesson.Epoch = s.epoch.recollection.Successions()
			lesson.Age = s.epoch.recollection.Age()
		}
	} else {
		lesson.Epoch, lesson.Age = s.memory.Successions(), s.memory.Age()
	}
	s.view = &walkerView{Step: step, Depth: depth,
		Watching: result.Verb == "wait" && j.fallback(s.choice.Sight) == "wait"}
	s.choice = nil
	return lesson, nil
}

func (r *runner) chooseWalker(hash spec.Hash) (string, error) {
	j := r.book
	if old := j.study.choice; old != nil {
		if old.Input != hash {
			return "", errors.New("Walker's frozen input changed on resume")
		}
		return string(old.Action), nil
	}
	sight, err := j.walkerSight()
	if err != nil {
		return "", err
	}
	action, policy := j.walkerFallback(sight)
	choice := walkerChoice{Sight: sight, Input: hash, Source: policyMemory, Action: action, Policy: policy}
	if err := j.append(entry{Kind: "chao-choice", Choice: &choice}, nil); err != nil {
		return "", err
	}
	return string(choice.Action), nil
}
