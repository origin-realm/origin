// Package atlas connects the local ATLAS evidence source to native CHRONOS.
package atlasbridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"

	"github.com/origin-realm/origin/chronos"
	world "github.com/origin-realm/origin/cmd/origin-replay/internal/atlas"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

// Decision is the allowlisted IRIS record. Raw Decrees, worker PIDs, filesystem
// paths, arbitrary payloads and even unprojected causal endpoints stay local.
type Decision struct {
	ID          spec.EventID        `json:"id"`
	Position    spec.LedgerPosition `json:"position"`
	Moment      spec.WorldMoment    `json:"moment"`
	Prefix      spec.Hash           `json:"prefix_root"`
	Action      string              `json:"action"`
	Verdict     string              `json:"verdict"`
	Reason      string              `json:"reason,omitempty"`
	Guard       string              `json:"guard,omitempty"`
	Parents     []spec.EventID      `json:"parents"`
	Attempt     string              `json:"attempt_id"`
	At          string              `json:"occurred_at,omitempty"`
	Producer    string              `json:"producer,omitempty"`
	SourceHash  spec.Hash           `json:"source_sha256,omitempty"`
	ArchiveHash spec.Hash           `json:"archive_receipt_sha256,omitempty"`
	Receipt     *world.Receipt      `json:"receipt,omitempty"`
	Denial      spec.EventID        `json:"denial,omitempty"`
	Job         string              `json:"job_id,omitempty"`
	Actor       spec.SelfID         `json:"actor,omitempty"`
	Version     int                 `json:"version,omitempty"`
	Patch       spec.Hash           `json:"patch_sha256,omitempty"`
}

type Card struct {
	Job      string       `json:"job_id"`
	Attempt  string       `json:"attempt_id"`
	Zone     string       `json:"zone_id"`
	Provider string       `json:"provider"`
	Model    string       `json:"model"`
	Slot     string       `json:"slot,omitempty"`
	Seat     spec.SelfID  `json:"seat"`
	State    string       `json:"state"`
	Started  spec.EventID `json:"started,omitempty"`
	Receipt  spec.EventID `json:"receipt,omitempty"`
	Return   spec.EventID `json:"return,omitempty"`
	Request  spec.EventID `json:"request,omitempty"`
	Check    spec.EventID `json:"check,omitempty"`
	Last     spec.EventID `json:"last"`
}

// Frame is either a full committed cut, or all visible positions after the
// caller's exact prior cut. Cards always describe the whole cut, not the delta.
// Genesis is an acknowledged anchor, not a decision row.
type Frame struct {
	Source  string               `json:"source"`
	Run     spec.RunID           `json:"run"`
	Realm   spec.Hash            `json:"realm_sha256"`
	Head    chronos.PrefixAnchor `json:"head"`
	Genesis chronos.PrefixAnchor `json:"genesis"`
	Cursor  string               `json:"cursor"`
	After   string               `json:"after,omitempty"`
	Reset   bool                 `json:"reset"`
	Rows    []Decision           `json:"rows"`
	Cards   []Card               `json:"cards"`
}

type record struct {
	Decision
	input  world.Input
	prayer spec.PrayerID
}

type projection struct {
	genesis chronos.PrefixAnchor

	run            spec.RunID
	realm          spec.Hash
	head           chronos.PrefixAnchor
	byID           map[spec.EventID]record
	byPrayer       map[spec.PrayerID]record
	cursors        map[string]spec.LedgerPosition
	rows           []record
	cards          map[string]Card
	open           map[spec.SelfID]string
	jobSeats       map[string]spec.SelfID
	commissions    map[string]commission
	lastDeed       spec.EventID
	workbookWrites json.RawMessage
}

func newProjection(run spec.RunID, realm spec.Hash) *projection {
	return &projection{
		run: run, realm: realm,
		byID: make(map[spec.EventID]record), byPrayer: make(map[spec.PrayerID]record),
		cursors: make(map[string]spec.LedgerPosition), cards: make(map[string]Card),
		open: make(map[spec.SelfID]string), jobSeats: make(map[string]spec.SelfID),
		commissions: make(map[string]commission),
	}
}

func (p *projection) read(page func(kernel.HistoryPageRequest) (kernel.HistoryPage, error), anchor func(spec.LedgerPosition) (chronos.PrefixAnchor, error)) error {
	request := kernel.HistoryPageRequest{After: p.lastDeed, Limit: 64}
	for {
		result, err := page(request)
		if err != nil {
			return err
		}
		for _, deed := range result.Deeds {
			if err := p.readDeed(deed, anchor); err != nil {
				return err
			}
			p.lastDeed = deed.Event.EventID
		}
		if result.Done {
			return nil
		}
		request = kernel.HistoryPageRequest{Cursor: result.Next, Limit: 64}
	}
}

func (p *projection) cursor(anchor chronos.PrefixAnchor) string {
	return fmt.Sprintf("%s@%d@%s", p.run, anchor.Position, anchor.PrefixRoot)
}

func (p *projection) readDeed(deed chronos.AionDecree, anchor func(spec.LedgerPosition) (chronos.PrefixAnchor, error)) error {
	event := deed.Event
	if event.RunID != p.run || event.AionContentHash != p.realm {
		return errors.New("atlas: history belongs to another run or realm")
	}
	switch event.Type {
	case "administration.genesis", "granted", "denied":
		head, err := anchor(event.LedgerPosition)
		if err != nil {
			return err
		}
		p.head = head
		p.cursors[p.cursor(head)] = head.Position
	case "prayer.resident-will":
		return nil
	default:
		return fmt.Errorf("atlas: unexpected native event type %s", event.Type)
	}
	if event.Type == "administration.genesis" {
		p.genesis = p.head
		return nil
	}

	var answer struct {
		Prayer spec.Prayer     `json:"prayer"`
		Law    spec.LawID      `json:"law_id"`
		Reason string          `json:"reason"`
		Writes json.RawMessage `json:"writes"`
	}
	if err := json.Unmarshal(event.Payload, &answer); err != nil || answer.Law != world.Law || answer.Prayer.VerbID != world.Verb {
		return errors.New("atlas: native decision has no ATLAS prayer")
	}
	input, err := world.ReadInput(answer.Prayer)
	if err != nil || answer.Prayer.SelfID == nil || *answer.Prayer.SelfID != world.Standing(input.Action) {
		return errors.New("atlas: native decision has no projectable evidence")
	}
	if _, exists := p.byPrayer[answer.Prayer.IntentID]; exists {
		return errors.New("atlas: repeated native decision identity")
	}
	row := Decision{
		ID: event.EventID, Position: event.LedgerPosition, Prefix: p.head.PrefixRoot, Moment: event.WorldTime,
		Action: input.Action, Verdict: event.Type, Reason: answer.Reason, Parents: make([]spec.EventID, 0),
		Attempt: input.Attempt, Denial: input.Denial, At: input.At,
	}
	for _, parent := range event.CausalParents {
		if _, visible := p.byID[parent]; visible {
			row.Parents = append(row.Parents, parent)
		}
	}
	if e := input.Worker; e != nil {
		row.Attempt, row.Producer, row.ArchiveHash, row.Receipt = e.Attempt, e.Source.Producer, e.Source.Evidence, e.Receipt
		if row.At == "" && e.OccurredAt != nil {
			row.At = *e.OccurredAt
		}
		row.SourceHash, err = spec.CanonicalDigest(*e)
		if err != nil {
			return err
		}
	}
	if e := input.Desk; e != nil {
		row.Job, row.At, row.Actor, row.Patch = e.Job, e.At, *answer.Prayer.SelfID, e.Patch
		row.SourceHash, err = spec.CanonicalDigest(*e)
		if err != nil {
			return err
		}
		if row.Action == world.DraftAdopted && row.Verdict == "denied" {
			row.Guard, err = world.ExplainAdoption(p.workbookWrites, *e)
			if err != nil {
				return err
			}
		}
		p.foldCommission(&row, e)
	}
	if row.Verdict == "granted" {
		p.workbookWrites = answer.Writes
	}
	rec := record{Decision: row, input: input, prayer: answer.Prayer.IntentID}
	p.byID[row.ID] = rec
	p.byPrayer[answer.Prayer.IntentID] = rec
	p.rows = append(p.rows, rec)
	foldCard(p.cards, rec)
	if row.Verdict == "granted" && input.Worker != nil {
		p.jobSeats[input.Worker.Job] = input.Seat
		switch row.Action {
		case world.ProcessStarted:
			p.open[input.Seat] = row.Attempt
		case world.ReceiptRecorded, world.WorkAbandoned:
			delete(p.open, input.Seat)
		}
	}
	return nil
}

func foldCard(cards map[string]Card, rec record) {
	card, exists := cards[rec.Attempt]
	if rec.Verdict != "granted" && rec.Action != world.WorkReturned {
		return
	}
	if e := rec.input.Worker; e != nil && !exists {
		card = Card{
			Job: e.Job, Attempt: e.Attempt, Zone: e.Zone, Provider: e.Provider,
			Model: e.Model, Slot: e.Slot, Seat: rec.input.Seat,
		}
	} else if !exists {
		return
	}
	switch rec.Action {
	case world.ProcessStarted:
		card.State, card.Started = "awaiting_receipt", rec.ID
	case world.ReceiptRecorded:
		card.State, card.Receipt = "exit_recorded", rec.ID
	case world.WorkAbandoned:
		card.State = "abandoned"
	case world.WorkReturned:
		card.State, card.Return = "refused", rec.ID
		if rec.Verdict == "granted" {
			card.State = "returned"
		}
	case world.CheckRequested:
		card.Request, card.Check = rec.ID, ""
	case world.CheckRecorded:
		card.Check = rec.ID
	}
	card.Last = rec.ID
	cards[rec.Attempt] = card
}

func (p *projection) frame(after string) Frame {
	position, known := p.cursors[after]
	frame := p.makeFrame(p.head, p.cards, position)
	frame.Reset = !known
	if known {
		frame.After = after
	}
	return frame
}

func (p *projection) past(position spec.LedgerPosition, anchor chronos.PrefixAnchor) Frame {
	cards := make(map[string]Card)
	for _, rec := range p.rows[:p.rowAfter(position)] {
		foldCard(cards, rec)
	}
	frame := p.makeFrame(anchor, cards, 0)
	frame.Reset = true
	return frame
}

func (p *projection) rowAfter(position spec.LedgerPosition) int {
	return sort.Search(len(p.rows), func(i int) bool { return p.rows[i].Position > position })
}

func (p *projection) makeFrame(head chronos.PrefixAnchor, cards map[string]Card, after spec.LedgerPosition) Frame {
	cut := p.rows[p.rowAfter(after):p.rowAfter(head.Position)]
	frame := Frame{
		Source: "chronos", Run: p.run, Realm: p.realm, Head: head, Cursor: p.cursor(head),
		Genesis: p.genesis,
		Rows:    make([]Decision, 0, len(cut)), Cards: make([]Card, 0, len(cards)),
	}
	for _, rec := range cut {
		// The API owns the returned mutable fields, not the projection.
		row := rec.Decision
		row.Parents = slices.Clone(row.Parents)
		if row.Receipt != nil {
			receipt := *row.Receipt
			if receipt.ExitCode != nil {
				exit := *receipt.ExitCode
				receipt.ExitCode = &exit
			}
			row.Receipt = &receipt
		}
		frame.Rows = append(frame.Rows, row)
	}
	for _, card := range cards {
		frame.Cards = append(frame.Cards, card)
	}
	sort.Slice(frame.Cards, func(i, j int) bool {
		return p.byID[frame.Cards[i].Last].Position > p.byID[frame.Cards[j].Last].Position
	})
	return frame
}

// Replay verifies both native and managed-moment journals before rendering the
// exact cut. A separately retained cursor distinguishes truncation from a run
// that really stopped at an earlier, internally valid prefix.
func Replay(config kernel.ManagedRunConfig, expect string) (Frame, error) {
	return ReplayView(config, expect, "", 0)
}

// ReplayView uses the old live observer's cut and cursor rules on a verified
// archive instead of opening a writable host. Position zero means the head.
func ReplayView(config kernel.ManagedRunConfig, expect, after string, position spec.LedgerPosition) (Frame, error) {
	read, err := kernel.InspectManagedReceipts(config)
	if err != nil {
		return Frame{}, err
	}
	state := read.State()
	if state.Open != nil {
		return Frame{}, kernel.ErrManagedMomentHeld
	}
	history, err := read.VerifiedHistory()
	if err != nil {
		return Frame{}, err
	}
	run, realm := history.World()
	p := newProjection(run, realm)
	if expect == "" || expect != p.cursor(state.Head) {
		return Frame{}, fmt.Errorf("atlas: expected cursor does not match native cut at %s", strconv.FormatUint(uint64(state.Head.Position), 10))
	}
	if err := p.read(history.ReadHistoryPage, history.PrefixAnchor); err != nil {
		return Frame{}, err
	}
	if position != 0 {
		anchor, err := history.PrefixAnchor(position)
		if err != nil {
			return Frame{}, err
		}
		return p.past(position, anchor), nil
	}
	return p.frame(after), nil
}
