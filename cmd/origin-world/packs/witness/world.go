/*
Package witness records a resident's encounter with an external world. Only
what the resident could see, their actual choice, and a matching observation
of the result enter this book. The book cannot predict or run that world.
*/
package witness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/worldpack/pack"
)

const (
	maxSteps   = 32768
	maxHistory = 256
	maxBatch   = 128
)

type observation struct {
	ID      int         `json:"id"`
	Frames  frameWindow `json:"frames"`
	Reading string      `json:"reading"`
	Through int         `json:"through"`
}

// A reading offer holds the controller's cut without creating an observation
// or exposing any of the experiences at that cut.
type readingOffer struct {
	ID               int         `json:"id"`
	Frames           frameWindow `json:"frames"`
	Through          int         `json:"through"`
	AllowPriorEffect bool        `json:"allow_prior_effect,omitempty"`
}

type choice struct {
	Request     int    `json:"request"`
	Observation int    `json:"observation"`
	Kind        string `json:"kind"`
	ReplyDigest string `json:"reply_digest,omitempty"`
}

type receipt struct {
	Request int    `json:"request"`
	Result  string `json:"result"`
}

type experience struct {
	Frames frameWindow `json:"frames"`
	Result string      `json:"result"`
	Source string      `json:"source"`
}

type state struct {
	ReadingOffer *readingOffer `json:"reading_offer,omitempty"`
	Observation  *observation  `json:"observation,omitempty"`
	Choice       *choice       `json:"choice,omitempty"`
	Receipt      *receipt      `json:"receipt,omitempty"`
	Experience   []experience  `json:"experience,omitempty"`
	Experiences  int           `json:"experiences"`
	Imported     int           `json:"imported"`
	Cognition    *cognition    `json:"cognition,omitempty"`
}

func New() pack.World {
	return pack.World{
		ID: "witness", Name: "Experience ledger", StepUnit: "turn", Steps: maxSteps,
		Controls: []pack.Control{{
			Key: "event", Type: "string", Name: "Observation (reading=evidence checks same-window conflicts; contrast checks opposite external evidence differing by one point), choice, or receipt",
			Note: `PowerShell 7.3+ default argument passing: --to 2 --input '{"event":"{\"op\":\"observe\",\"at\":1,\"frames\":[[false]],\"reading\":\"recent\"}"}'; at=current head, --to=at+1; frames use this ledger's shape. reading is optional; recent=the two most recent outcomes; contrast=external evidence differing by one point.`,
		}},
		Initial: func() ([]byte, error) { return json.Marshal(state{}) },
		Accepts: accepts,
		Advance: advance,
		Change:  change,
		View:    view,
	}
}

func change(_ int, previous, input []byte) ([]byte, error) {
	var edits map[string]json.RawMessage
	if err := json.Unmarshal(input, &edits); err != nil || edits == nil || len(edits) != 0 {
		return nil, errors.New("Experience ledger accepts only empty forks that do not alter past experience")
	}
	var s state
	if err := json.Unmarshal(previous, &s); err != nil {
		return nil, err
	}
	if s.ReadingOffer != nil {
		return nil, errors.New("Cannot fork an unfinished experience with a pending pre-question reading")
	}
	if s.unfinished() {
		return nil, errors.New("Cannot fork an unfinished experience with a pending observation or external action")
	}
	return bytes.Clone(previous), nil
}

func (s state) status() string {
	switch {
	case s.ReadingOffer != nil:
		return "reading_offered"
	case s.Observation == nil:
		return "idle"
	case s.Choice == nil:
		return "offered"
	case s.Choice.Kind == "act" && s.Receipt == nil:
		return "pending"
	default:
		return "closed"
	}
}

func (s state) unfinished() bool {
	switch s.status() {
	case "reading_offered", "offered", "pending":
		return true
	default:
		return false
	}
}

func accepts(step int, previous, input []byte) error {
	_, _, err := transition(step, previous, input)
	return err
}

func advance(step int, previous, input []byte) ([]byte, error) {
	s, event, err := transition(step, previous, input)
	if err != nil {
		return nil, err
	}
	if event.Op == "" {
		return bytes.Clone(previous), nil // An empty tick never creates an encounter.
	}
	if event.Op == "observe" || event.Op == "choose_reading" {
		observed := s.Observation
		history, err := s.prefix(&observed.Through)
		if err != nil {
			return nil, err
		}
		s.Cognition, err = recall(history, observed.Frames, observed.Reading)
		if err != nil {
			return nil, err
		}
	}
	return json.Marshal(s)
}

func transition(step int, previous, input []byte) (state, operation, error) {
	var s state
	if err := json.Unmarshal(previous, &s); err != nil {
		return s, operation{}, err
	}
	event, err := decodeOperation(input)
	if err != nil {
		return s, event, err
	}
	if event.Op == "" {
		if s.ReadingOffer != nil {
			return s, event, errors.New("Cannot advance an empty turn while a reading is pending")
		}
		return s, event, nil
	}
	if *event.At != step-1 {
		return s, event, fmt.Errorf("Observation cursor changed: request was based on %d, current is %d", *event.At, step-1)
	}
	switch event.Op {
	case "observe":
		err = s.observe(step, event)
	case "offer_reading":
		err = s.offerReading(step, event)
	case "choose_reading":
		err = s.chooseReading(step, event)
	case "choose":
		err = s.choose(step, event)
	case "settle":
		err = s.settle(event)
	case "import":
		err = s.ingest(event)
	}
	return s, event, err
}

func (s *state) observe(step int, event operation) error {
	if s.unfinished() {
		return errors.New("An observation or action is already pending")
	}
	if err := s.checkFrames(event.Frames); err != nil {
		return err
	}
	if _, err := s.prefix(event.Through); err != nil {
		return err
	}
	reading := event.Reading
	if reading == "" {
		reading = "adaptive"
	}
	through := s.Experiences
	if event.Through != nil {
		through = *event.Through
	}
	s.Observation = &observation{ID: step, Frames: event.Frames, Reading: reading, Through: through}
	s.Choice, s.Receipt = nil, nil
	return nil
}

func (s *state) offerReading(step int, event operation) error {
	if s.unfinished() {
		return errors.New("A reading, observation, or action is already pending")
	}
	// Leave room for selection, the formal choice, and a possible receipt.
	if step > maxSteps-3 {
		return errors.New("Not enough steps remain to complete the reading and any possible external action")
	}
	if err := s.checkFrames(event.Frames); err != nil {
		return err
	}
	if _, err := s.prefix(event.Through); err != nil {
		return err
	}
	through := s.Experiences
	if event.Through != nil {
		through = *event.Through
	}
	s.ReadingOffer = &readingOffer{
		ID: step, Frames: event.Frames, Through: through, AllowPriorEffect: event.AllowPriorEffect,
	}
	s.Observation, s.Choice, s.Receipt, s.Cognition = nil, nil, nil, nil
	return nil
}

func (s *state) chooseReading(step int, event operation) error {
	offer := s.ReadingOffer
	if offer == nil || offer.ID != event.Offer || step != offer.ID+1 {
		return errors.New("Reading selection does not match the current pending reading")
	}
	if !validOfferedReading(event.Reading, offer.AllowPriorEffect) {
		return errors.New("This pre-question offer did not include that reading")
	}
	if _, err := s.prefix(&offer.Through); err != nil {
		return err
	}
	s.Observation = &observation{ID: step, Frames: offer.Frames, Reading: event.Reading, Through: offer.Through}
	s.ReadingOffer = nil
	return nil
}

func (s *state) choose(step int, event operation) error {
	if s.status() != "offered" || event.Observation != s.Observation.ID {
		return errors.New("Choice does not match the observation awaiting a choice")
	}
	s.Choice = &choice{Request: step, Observation: event.Observation, Kind: event.Choice, ReplyDigest: event.ReplyDigest}
	if event.Choice != "act" {
		s.remember(experience{Frames: s.Observation.Frames, Result: "no-action", Source: "resident"})
	}
	return nil
}

func (s *state) settle(event operation) error {
	if s.status() != "pending" || event.Request != s.Choice.Request {
		return errors.New("Receipt does not match the same unsettled action")
	}
	s.Receipt = &receipt{Request: event.Request, Result: event.Result}
	s.remember(experience{Frames: s.Observation.Frames, Result: event.Result, Source: "resident"})
	return nil
}

func (s *state) ingest(event operation) error {
	if s.unfinished() {
		return errors.New("Cannot import external witness data while the resident's observation or action is unfinished")
	}
	if *event.From != s.Imported {
		return errors.New("External witness cursor is invalid; records cannot be imported twice")
	}
	for _, record := range event.Records {
		if err := s.checkFrames(record.Frames); err != nil {
			return err
		}
		s.remember(record)
	}
	s.Imported += len(event.Records)
	return nil
}

func (s *state) checkFrames(frames frameWindow) error {
	switch {
	case s.Observation != nil:
		return frames.sameShape(s.Observation.Frames)
	case len(s.Experience) != 0:
		return frames.sameShape(s.Experience[0].Frames)
	default:
		return nil
	}
}

func (s *state) remember(e experience) {
	if len(s.Experience) == maxHistory {
		s.Experience = s.Experience[1:]
	}
	s.Experience = append(s.Experience, e)
	s.Experiences++
}

func (s state) prefix(through *int) ([]experience, error) {
	if through == nil || *through == s.Experiences {
		return s.Experience, nil
	}
	if *through == 0 {
		return nil, nil
	}
	if *through > s.Experiences || s.Experiences > len(s.Experience) {
		return nil, errors.New("That experience prefix does not exist or is outside the range that can be reconstructed from recent history")
	}
	return s.Experience[:*through], nil
}

func view(raw []byte) (map[string]any, error) {
	var s state
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	// Do not place raw accumulated experiences or controller inputs in show.
	return map[string]any{
		"status": s.status(), "observation": s.Observation,
		"choice": s.Choice, "receipt": s.Receipt, "cognition": s.Cognition,
		"imported": s.Imported, "experiences": s.Experiences,
	}, nil
}
