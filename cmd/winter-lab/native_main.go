package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident/reading"
	"github.com/origin-realm/origin/proto/spec"
)

type nativeRound struct {
	Asks           []Ask
	Answers        []Answer
	Events         []spec.EventID
	EventPositions []spec.LedgerPosition
	LookEvents     []spec.EventID
	LookPositions  []spec.LedgerPosition
	SettleEvent    spec.EventID
	SettlePosition spec.LedgerPosition
	Entries        []Entry
}

type nativeReplay struct {
	Version  int
	Run      string
	Complete bool
	Deeds    int
	Anchor   chronos.PrefixAnchor
	Rounds   []nativeRound
	Open     *nativeRound `json:",omitempty"`
}

type winterHost struct {
	winterRealm
	stone  *chronos.Ledger
	rt     *kernel.Runtime
	state  State
	open   nativeRound
	rounds []nativeRound
}

func openWinter(w winterRealm, mode, directory string) (*winterHost, error) {
	h := &winterHost{winterRealm: w, state: w.initial()}
	hosted, err := w.summon()
	if err != nil {
		return nil, fmt.Errorf("summon winter: %w", err)
	}
	path := filepath.Join(directory, string(w.run)+".winterlab.journal")
	self := w.seats[0].SelfID
	if mode != "serve" {
		h.stone, err = chronos.InspectAnchoredJournal(path)
		if err != nil {
			return nil, err
		}
		h.rt, err = hosted.NewRuntime(w.run, self)
		if err != nil {
			return nil, err
		}
		verification, err := h.stone.Verify(h.rt, hosted.Realm().GenesisCheckpoint())
		if err != nil {
			return nil, err
		}
		if !verification.Verified() {
			return nil, fmt.Errorf("native replay diverged: %+v", verification.Divergence)
		}
		return h, h.scan()
	}
	_, err = os.Stat(path)
	create := errors.Is(err, os.ErrNotExist)
	if err != nil && !create {
		return nil, err
	}
	h.stone, err = chronos.OpenAnchoredAionJournal(path, hosted.Realm(), create)
	if err != nil {
		return nil, err
	}
	if create {
		h.rt, err = hosted.NewRuntimeOnStone(w.run, self, h.stone)
		if err == nil {
			_, err = h.rt.Begin()
		}
	} else {
		h.rt, err = hosted.ResumeRuntime(w.run, self, h.stone)
	}
	if err == nil {
		err = h.scan()
	}
	if err != nil {
		return nil, errors.Join(err, h.stone.Release())
	}
	return h, nil
}

func (h *winterHost) prayer(moment spec.WorldMoment, id int, verb, item string, seen spec.EventID) spec.Prayer {
	seat := h.seats[id-1]
	payload := encodeNative(map[string]string{"item": item})
	digest := sha256.Sum256(encodeNative([]any{h.run, moment, seat.SelfID, verb, payload, seen}))
	prayer := spec.Prayer{
		RunID: h.run, IntentID: spec.PrayerID(fmt.Sprintf("winter-lab-plan-%x", digest)),
		VerbID: spec.VerbID(verb), RequestedAt: moment, Origin: spec.OriginResidentWill,
		SelfID: &seat.SelfID, IncarnationID: &seat.IncarnationID, MindEpochID: &seat.MindEpochID,
		Payload: payload,
	}
	if seen != "" {
		prayer.CausalParents = []spec.EventID{seen}
	}
	return prayer
}

func (h *winterHost) gaze(id int, deed chronos.AionDecree) (Ask, error) {
	var ask Ask
	seat := h.seats[id-1]
	de, err := reading.DeliveryAt(h.rt, seat.SelfID, deed.Event.EventID)
	if err != nil {
		return ask, err
	}
	p := de.Percept
	if p.SelfID != seat.SelfID || p.IncarnationID != seat.IncarnationID || p.MindEpochID != seat.MindEpochID ||
		p.DeliveryEventID != deed.Event.EventID || p.WorldTime != deed.Event.WorldTime ||
		de.MemoryReceipt != nil || len(deed.Percepts) != 1 {
		return ask, errors.New("delivery is not this resident's private dawn")
	}
	if err := p.Sanctify(); err != nil {
		return ask, err
	}
	var fields struct {
		Dawn Ask `json:"dawn"`
	}
	if err := strictNative(p.Observation, &fields); err != nil {
		return ask, err
	}
	if fields.Dawn != h.makeAsk(h.state, id) {
		return ask, errors.New("recorded private dawn differs from the recomputed view")
	}
	return fields.Dawn, nil
}

type nativePayload struct {
	Prayer spec.Prayer
	Writes map[string]json.RawMessage
}

func (h *winterHost) scan() error {
	reader := h.stone.Deeds()
	if len(reader) == 0 || reader[0].Event.Type != "administration.genesis" || len(reader[0].Percepts) != len(h.seats) {
		return errors.New("journal has no matching genesis")
	}
	if (len(reader)-1)%2 != 0 {
		return errors.New("journal stops inside a native prayer: preserve the original; this host cannot resume an unanswered cause")
	}
	for index := 1; index < len(reader); index += 2 {
		moment := spec.WorldMoment((index - 1) / 2)
		if reader[index].Event.WorldTime != moment || reader[index+1].Event.WorldTime != moment {
			return fmt.Errorf("moment %d: unexpected native clock", moment)
		}
		if err := h.inspectPair(reader[index], reader[index+1]); err != nil {
			return fmt.Errorf("moment %d: %w", moment, err)
		}
	}
	return nil
}

func (h *winterHost) inspectPair(cause, deed chronos.AionDecree) error {
	if deed.Cause != cause.Event.EventID || cause.Event.Type != "prayer.resident-will" || deed.Event.Type != "granted" {
		return fmt.Errorf("native prayer was not granted: %s", string(deed.Event.Payload))
	}
	var proposal, outcome nativePayload
	if err := json.Unmarshal(cause.Event.Payload, &proposal); err != nil {
		return err
	}
	if err := json.Unmarshal(deed.Event.Payload, &outcome); err != nil {
		return err
	}
	ids := active(h.state)
	var prayer spec.Prayer
	var answer Answer
	index := len(h.open.Answers)
	var writes []string
	switch {
	case len(h.open.Asks) < len(ids):
		id := ids[len(h.open.Asks)]
		prayer = h.prayer(cause.Event.WorldTime, id, "look", "dawn", "")
		writes = []string{looksPath}
	case index < len(ids):
		var args map[string]string
		if err := json.Unmarshal(proposal.Prayer.Payload, &args); err != nil {
			return err
		}
		if err := strictNative([]byte(args["item"]), &answer); err != nil {
			return err
		}
		if err := answer.check(h.open.Asks[index], h.planDays()); err != nil {
			return err
		}
		verb := "plan"
		writes = []string{plansPath}
		if index == len(ids)-1 {
			verb = "settle"
			writes = []string{statePath, entriesPath, looksPath, plansPath}
		}
		prayer = h.prayer(cause.Event.WorldTime, ids[index], verb, string(encodeNative(answer)), h.open.LookEvents[index])
	default:
		return errors.New("native prayer after the winter or population ended")
	}
	slices.Sort(writes)
	if !prayerEqual(prayer, proposal.Prayer) || !prayerEqual(prayer, outcome.Prayer) ||
		!slices.Equal(deed.Wrote, writes) {
		return errors.New("native prayer or writes differ from the required dawn sequence")
	}

	if prayer.VerbID == "look" {
		ask, err := h.gaze(ids[len(h.open.Asks)], deed)
		if err != nil {
			return err
		}
		h.open.Asks = append(h.open.Asks, ask)
		h.open.LookEvents = append(h.open.LookEvents, deed.Event.EventID)
		h.open.LookPositions = append(h.open.LookPositions, deed.Event.LedgerPosition)
		return nil
	}

	h.open.Answers = append(h.open.Answers, answer)
	h.open.Events = append(h.open.Events, deed.Event.EventID)
	h.open.EventPositions = append(h.open.EventPositions, deed.Event.LedgerPosition)
	if prayer.VerbID != "settle" {
		return nil
	}
	day := h.state.Day
	entries := settle(&h.state, h.open.Answers, h.weather.Days)
	if h.state.Day <= day {
		return errors.New("settlement did not advance to another day")
	}
	var recorded dawnRecord
	var state State
	if err := json.Unmarshal(outcome.Writes[entriesPath], &recorded); err != nil {
		return fmt.Errorf("read retained entries: %w", err)
	}
	if err := json.Unmarshal(outcome.Writes[statePath], &state); err != nil {
		return fmt.Errorf("read retained body state: %w", err)
	}
	if recorded.Day != day || !bytes.Equal(encodeNative(recorded.Entries), encodeNative(entries)) ||
		!bytes.Equal(encodeNative(state), encodeNative(h.state)) {
		return errors.New("retained entries or body state differ from independent settlement")
	}
	h.open.SettleEvent, h.open.SettlePosition = deed.Event.EventID, deed.Event.LedgerPosition
	h.open.Entries = entries
	h.rounds = append(h.rounds, h.open)
	h.open = nativeRound{}
	return nil
}

func prayerEqual(expected, recorded spec.Prayer) bool {
	a, err := spec.CanonicalBytes(expected)
	if err != nil {
		return false
	}
	b, err := spec.CanonicalBytes(recorded)
	return err == nil && bytes.Equal(a, b)
}

func (h *winterHost) process(id int, verb, item string, seen spec.EventID) error {
	moment, err := h.rt.NextMoment()
	if err != nil {
		return err
	}
	prayer := h.prayer(moment, id, verb, item, seen)
	deeds, err := h.rt.ProcessMoment(moment, []spec.Prayer{prayer})
	if err != nil {
		return err
	}
	if len(deeds) != 2 {
		return fmt.Errorf("moment %d wrote %d native deeds, expected a cause and its decision", moment, len(deeds))
	}
	return h.inspectPair(deeds[0], deeds[1])
}

func (h *winterHost) anchor() (chronos.PrefixAnchor, error) {
	return h.stone.PrefixAnchor(spec.LedgerPosition(h.stone.DeedCount()))
}

func (h *winterHost) serve(source io.Reader, out io.Writer) error {
	in := bufio.NewScanner(source)
	in.Buffer(make([]byte, 4096), 1<<20)
	writer := json.NewEncoder(out)
	for ids := active(h.state); len(ids) != 0; ids = active(h.state) {
		for i := len(h.open.Asks); i < len(ids); i++ {
			if err := h.process(ids[i], "look", "dawn", ""); err != nil {
				return err
			}
		}
		prefix, err := h.anchor()
		if err != nil {
			return err
		}
		if err := writer.Encode(struct {
			Asks    []Ask                `json:"asks"`
			Applied int                  `json:"applied"`
			Prefix  chronos.PrefixAnchor `json:"prefix"`
		}{h.open.Asks, len(h.open.Answers), prefix}); err != nil {
			return err
		}
		if !in.Scan() {
			if err := in.Err(); err != nil {
				return err
			}
			return errors.New("client stopped after a durable dawn; restart serve on this directory to continue")
		}
		var answers []Answer
		if err := strictNative(in.Bytes(), &answers); err != nil {
			return fmt.Errorf("invalid dawn answer array: %w", err)
		}
		if len(answers) != len(ids) {
			return fmt.Errorf("need one answer per dawn resident: got %d, want %d", len(answers), len(ids))
		}
		for i, answer := range answers {
			if err := answer.check(h.open.Asks[i], h.planDays()); err != nil {
				return fmt.Errorf("resident %d: %w", ids[i], err)
			}
			if i < len(h.open.Answers) && !bytes.Equal(encodeNative(h.open.Answers[i]), encodeNative(answer)) {
				return fmt.Errorf("resident %d already has a different durable answer; replay the saved receipt", ids[i])
			}
		}
		for i := len(h.open.Answers); i < len(answers); i++ {
			verb := "plan"
			if i == len(answers)-1 {
				verb = "settle"
			}
			if err := h.process(ids[i], verb, string(encodeNative(answers[i])), h.open.LookEvents[i]); err != nil {
				return fmt.Errorf("plan %d on day %d: %w", ids[i], answers[i].Day, err)
			}
		}
	}
	if len(h.open.Asks) != 0 {
		return errors.New("winter stopped with a pending dawn")
	}
	prefix, err := h.anchor()
	if err != nil {
		return err
	}
	return writer.Encode(struct {
		Done   bool                 `json:"done"`
		Prefix chronos.PrefixAnchor `json:"prefix"`
	}{true, prefix})
}

func (h *winterHost) replay(mode string, out io.Writer) error {
	anchor, err := h.anchor()
	if err != nil {
		return err
	}
	result := nativeReplay{
		Version: h.version(), Run: string(h.run), Complete: len(active(h.state)) == 0,
		Deeds: h.stone.DeedCount(), Anchor: anchor, Rounds: h.rounds,
	}
	if !result.Complete && mode == "replay" {
		return errors.New("winter incomplete; use replay-prefix to inspect the retained history")
	}
	if len(h.open.Asks) > 0 {
		result.Open = &h.open
	}
	return json.NewEncoder(out).Encode(result)
}

func nativeMain(args []string, in io.Reader, out io.Writer) (err error) {
	if len(args) != 4 {
		return errors.New("usage: winter-lab serve|replay|replay-prefix|effects WEATHER.json DIRECTORY RUN")
	}
	mode, weatherPath, directory, run := args[0], args[1], args[2], args[3]
	switch mode {
	case "serve", "replay", "replay-prefix", "effects":
	default:
		return errors.New("mode must be serve, replay, replay-prefix or effects")
	}
	forecast, err := readWeather(weatherPath)
	if err != nil {
		return fmt.Errorf("read weather: %w", err)
	}
	world, err := newWinter(run, forecast)
	if err != nil {
		return err
	}
	h, err := openWinter(world, mode, directory)
	if err != nil {
		return err
	}
	if mode == "serve" {
		defer func() { err = errors.Join(err, h.stone.Release()) }()
		return h.serve(in, out)
	}
	if mode == "effects" {
		return h.effects(out)
	}
	return h.replay(mode, out)
}

func main() {
	if err := nativeMain(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "winter-lab:", err)
		os.Exit(1)
	}
}
