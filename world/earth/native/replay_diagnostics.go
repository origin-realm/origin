package native

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
	"github.com/origin-realm/origin/world/earth/model"
)

// ReplayDiagnostics collects private observations during the one semantic
// replay. Open and Day see candidates against a structurally read plan, not
// native authority. Their output must be discarded unless VerifyDiagnostics
// returns a complete, identical, semantically verified History.
type ReplayDiagnostics struct {
	Open func(History) error
	Day  func(model.DayReceipt, chronos.PrefixAnchor) error
}

// VerifyDiagnostics never opens a writer or computes a day twice to get its
// diagnostics. It verifies the same native steps and control ACKs as Verify.
func (r Runner) VerifyDiagnostics(hooks ReplayDiagnostics) (History, error) {
	replay, err := r.attachDiagnostics(hooks, -1)
	if err != nil {
		return History{}, err
	}
	verified, err := r.Verify()
	if err != nil {
		return History{}, err
	}
	if err := replay.confirm(verified); err != nil {
		return History{}, err
	}
	return verified, nil
}

// The plan is advisory. OpenManagedRun or InspectManagedReceipts still
// performs the authoritative semantic replay, including the control journal.
// No private sample may be published or fund a suffix until confirm succeeds.
type diagnosticReplay struct {
	plan      History
	seen      int
	confirmed bool
}

func (r *Runner) attachDiagnostics(hooks ReplayDiagnostics, expected int) (*diagnosticReplay, error) {
	if hooks.Open == nil || hooks.Day == nil || r.Step == nil {
		return nil, errors.New("earth native: require a physical step and both private replay observers")
	}
	plan, err := r.diagnosticPlan()
	if err != nil {
		return nil, err
	}
	if expected >= 0 && len(plan.Days) != expected {
		return nil, fmt.Errorf("earth native: expected next moment %d, found %d in the closed receipt plan; use the last acknowledged day", expected, len(plan.Days))
	}
	if err := hooks.Open(ownedHistory(plan)); err != nil {
		return nil, err
	}
	check := &diagnosticReplay{plan: plan}
	step := r.Step
	r.Step = func(previous model.DayReceipt, day int) (model.DayReceipt, error) {
		if check.confirmed {
			return step(previous, day)
		}
		h := &check.plan
		if day < 1 || day > len(h.Days) || (day != check.seen && day != check.seen+1) {
			return model.DayReceipt{}, fmt.Errorf("earth native: unexpected replay day %d after %d", day, check.seen)
		}
		prior := h.Initial
		if day > 1 {
			prior = h.Days[day-2]
		}
		if !reflect.DeepEqual(previous, prior) {
			return model.DayReceipt{}, fmt.Errorf("earth native: diagnostic replay predecessor differs at day %d", day)
		}
		computed, err := step(previous, day)
		if err != nil {
			return model.DayReceipt{}, err
		}
		if !reflect.DeepEqual(computed, h.Days[day-1]) {
			return model.DayReceipt{}, fmt.Errorf("earth native: full diagnostic receipt differs at day %d", day)
		}
		if day != check.seen {
			if err := hooks.Day(ownedReceipt(computed), h.Cuts[day]); err != nil {
				return model.DayReceipt{}, fmt.Errorf("earth native: private diagnostics at day %d: %w", day, err)
			}
			check.seen = day
		}
		return computed, nil
	}
	return check, nil
}

func (d *diagnosticReplay) confirm(h History) error {
	if d.confirmed || d.seen != len(h.Days) || !reflect.DeepEqual(d.plan, h) {
		return errors.New("earth native: replay plan differs from the complete verified receipts and cuts")
	}
	d.confirmed = true
	d.plan = History{}
	return nil
}

// The first pass only projects compact receipts and candidate ACKs. Neither
// these values nor the ledger's structural inspection establish verification.
func (r Runner) diagnosticPlan() (History, error) {
	w, err := r.load()
	if err != nil {
		return History{}, err
	}
	var result History
	err = chronos.WithJournalReadOwnership(w.config.JournalPath, func() error {
		stone, err := chronos.InspectAnchoredJournal(w.config.JournalPath)
		if err != nil {
			return err
		}
		defer stone.Release()

		birth, acks, err := diagnosticACKs(w.config.MomentPath)
		if err != nil {
			return err
		}
		// Before Verify the stone refuses PrefixAnchor by design. Use only
		// the candidate anchors found in the control file here; the actual
		// verified stone anchors must all equal them before anything escapes.
		state := kernel.ManagedMomentState{Head: birth}
		if len(acks) != 0 {
			state.Latest = &acks[len(acks)-1]
			state.Head = state.Latest.Anchor
		}
		anchor := func(position spec.LedgerPosition) (chronos.PrefixAnchor, error) {
			if position == birth.Position {
				return birth, nil
			}
			day := int((position - 1) / 2)
			if day < 1 || day > len(acks) || acks[day-1].Anchor.Position != position {
				return chronos.PrefixAnchor{}, fmt.Errorf("earth native: candidate ACK missing at position %d", position)
			}
			return acks[day-1].Anchor, nil
		}
		var cursor chronos.RetainedCursor
		page := func(req kernel.HistoryPageRequest) (kernel.HistoryPage, error) {
			p, err := stone.ReadRetainedPage(chronos.RetainedPageRequest{Cursor: cursor, Limit: req.Limit})
			if err != nil {
				return kernel.HistoryPage{}, err
			}
			cursor = p.Next
			return kernel.HistoryPage{Deeds: p.Deeds, Done: p.Done}, nil
		}
		result, err = r.project(state, page, anchor)
		if err != nil {
			return err
		}
		if len(acks)+1 != len(result.Cuts) || result.Cuts[0] != birth {
			return errors.New("earth native: candidate ACK sequence lacks its exact birth or days")
		}
		for i, ack := range acks {
			if ack.Anchor != result.Cuts[i+1] {
				return fmt.Errorf("earth native: candidate ACK does not bind day %d", i+1)
			}
		}
		return nil
	})
	if err != nil {
		return History{}, err
	}
	result.AionID = string(w.config.Realm.Realm().Identity.AionID)
	result.WorldHash = w.config.Realm.ContentHash()
	result.RunID = w.config.Run
	return result, nil
}

func diagnosticACKs(path string) (chronos.PrefixAnchor, []kernel.ManagedMomentCut, error) {
	file, err := os.Open(path)
	if err != nil {
		return chronos.PrefixAnchor{}, nil, err
	}
	defer file.Close()
	var birth chronos.PrefixAnchor
	var acks []kernel.ManagedMomentCut
	reader := bufio.NewScanner(file)
	reader.Buffer(make([]byte, 4096), chronos.VERSE_LIMIT_BYTES)
	var last string
	for reader.Scan() {
		var frame struct {
			Kind  string                   `json:"kind"`
			Found *chronos.PrefixAnchor    `json:"found"`
			Ack   *kernel.ManagedMomentCut `json:"ack"`
		}
		if err := json.Unmarshal(reader.Bytes(), &frame); err != nil {
			return chronos.PrefixAnchor{}, nil, err
		}
		if last == "" && frame.Kind == "found" && frame.Found != nil {
			birth = *frame.Found
		}
		if frame.Kind == "ack" {
			if frame.Ack == nil || !frame.Ack.Final || frame.Ack.Completeness != kernel.MomentComplete || int(frame.Ack.Moment) != len(acks) {
				return chronos.PrefixAnchor{}, nil, errors.New("earth native: incomplete or out-of-order diagnostic ACK")
			}
			acks = append(acks, *frame.Ack)
		}
		last = frame.Kind
	}
	if err := reader.Err(); err != nil {
		return chronos.PrefixAnchor{}, nil, err
	}
	if birth.Position != 1 || (last != "ack" && !(last == "found" && len(acks) == 0)) {
		return chronos.PrefixAnchor{}, nil, errors.New("earth native: diagnostic replay requires a closed archive")
	}
	return birth, acks, nil
}
