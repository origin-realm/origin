// Package workroom verifies a read-only projection of a stopped Workroom job.
package workroom

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	maxRecords     = 512
	maxRecordBytes = 64 << 10
	maxInputBytes  = 2 << 20
	maxPaths       = 4096
	maxPieces      = 3
	pageSize       = 32
)

// Record is a step projected from the recorded job history. Only apply
// records carry Paths, in the order of the displayed patch's relative paths.
type Record struct {
	Seq                                      int
	Who, Kind, State, Read, Want, ApprovedBy string
	EventID, CausedBy                        string
	Paths                                    []string
}

// Verify checks one nonempty job in its original order, starting at Seq 1.
// A call allows 512 records, 64 KiB of UTF-8 text per record, 2 MiB in total,
// and 4096 paths per request-write. At most three pieces and six participants
// may appear, and history is read in pages of up to 32 deeds.
// The world, its original run and a separate replay runtime live only in memory.
// A nil result checks action, attributed actor, order and replay, not the
// source ledger's authenticity, answer accuracy or a real filesystem effect.
func Verify(ctx context.Context, records []Record) error {
	if ctx == nil {
		return fmt.Errorf("%w: missing context", errInvalidHistory)
	}
	names, err := participants(ctx, records)
	if err != nil {
		return err
	}
	world, seats, err := summon(names)
	if err != nil {
		return fmt.Errorf("summon workroom: %w", err)
	}
	stone := chronos.NewAionLedger(world.Realm())
	observer := seats[owner].SelfID
	live, err := world.NewRuntimeOnStone(runID, observer, stone)
	if err != nil {
		return err
	}
	if _, err := live.Begin(); err != nil {
		return err
	}
	for _, v := range records {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := inscribe(live, seats[v.Who], v); err != nil {
			return fmt.Errorf("workroom step %d (%s): %w", v.Seq, v.Kind, err)
		}
	}
	first, err := readFrames(ctx, live, observer, seats, records)
	if err != nil {
		return fmt.Errorf("workroom live history: %w", err)
	}
	fresh, err := world.NewRuntime(runID, observer)
	if err != nil {
		return err
	}
	checked, err := stone.Verify(cancelableReplay{Runtime: fresh, ctx: ctx}, world.Realm().GenesisCheckpoint())
	if err != nil {
		return fmt.Errorf("workroom replay: %w", err)
	}
	if !checked.Verified() {
		return fmt.Errorf("workroom replay: %w", checked.Divergence)
	}
	if checked.Deeds != len(first) {
		return fmt.Errorf("%w: workroom replay checked %d of %d deeds", errInvalidHistory, checked.Deeds, len(first))
	}
	again, err := readFrames(ctx, fresh, observer, seats, records)
	if err != nil {
		return fmt.Errorf("workroom replay history: %w", err)
	}
	if !slices.Equal(first, again) {
		return fmt.Errorf("%w: workroom frames changed after replay", errInvalidHistory)
	}
	return ctx.Err()
}

func participants(ctx context.Context, records []Record) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(records) == 0 || len(records) > maxRecords {
		return nil, fmt.Errorf("%w: expected 1..%d records", errInvalidHistory, maxRecords)
	}
	if records[0].Kind != "intent" || records[0].Who != owner {
		return nil, fmt.Errorf("%w: first step is not the owner's intent", errInvalidHistory)
	}
	var total int
	names := make([]string, 0, maxPieces+3)
	for i, v := range records {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if v.Seq != i+1 || verb(v) == "" || strings.TrimSpace(v.Who) == "" || len(v.Paths) > maxPaths {
			return nil, fmt.Errorf("%w: malformed step at position %d", errInvalidHistory, i+1)
		}
		if i == 0 && v.CausedBy != "" || i != 0 && (v.EventID != "" || v.CausedBy != records[0].EventID) {
			return nil, fmt.Errorf("%w: unrelated commission at step %d", errInvalidHistory, v.Seq)
		}
		fields := []string{v.Who, v.Kind, v.State, v.Read, v.Want, v.ApprovedBy, v.EventID, v.CausedBy}
		fields = append(fields, v.Paths...)
		var size int
		for _, field := range fields {
			if len(field) > maxRecordBytes-size || !utf8.ValidString(field) {
				return nil, fmt.Errorf("%w: invalid text or size at step %d", errInvalidHistory, v.Seq)
			}
			size += len(field)
		}
		total += size
		if total > maxInputBytes {
			return nil, fmt.Errorf("%w: input text exceeds %d bytes", errInvalidHistory, maxInputBytes)
		}
		if !slices.Contains(names, v.Who) {
			if len(names) == cap(names) {
				return nil, fmt.Errorf("%w: too many participants", errInvalidHistory)
			}
			names = append(names, v.Who)
		}
	}
	return names, nil
}

func inscribe(rt *kernel.Runtime, seat spec.DeclaredResident, v Record) error {
	body, err := json.Marshal(recordedAction{Record: v})
	if err != nil {
		return err
	}
	moment, err := rt.NextMoment()
	if err != nil {
		return err
	}
	prayer := spec.Prayer{
		RunID: runID, IntentID: prayerID(v.Seq), VerbID: verb(v), RequestedAt: moment,
		SelfID: &seat.SelfID, IncarnationID: &seat.IncarnationID, MindEpochID: &seat.MindEpochID,
		Origin: spec.OriginResidentWill, Payload: body,
	}
	deeds, err := rt.ProcessMoment(moment, []spec.Prayer{prayer})
	if err != nil {
		return err
	}
	// A historical failure is legal evidence. This denial instead means
	// the submitted history itself violated the declared workroom rules.
	if len(deeds) != 2 || deeds[1].Event.Type != "granted" {
		return fmt.Errorf("%w: the workroom law did not accept this recorded action", errInvalidHistory)
	}
	return nil
}

func prayerID(seq int) spec.PrayerID { return spec.PrayerID(fmt.Sprintf("workroom-step-%d", seq)) }

type cancelableReplay struct {
	*kernel.Runtime
	ctx context.Context
}

func (r cancelableReplay) Reexecute(deed chronos.AionDecree) (chronos.AionDecree, error) {
	if err := r.ctx.Err(); err != nil {
		return chronos.AionDecree{}, err
	}
	return r.Runtime.Reexecute(deed)
}

type frame struct {
	event   spec.EventID
	payload spec.Hash
	state   spec.Hash
}

func readFrames(ctx context.Context, rt *kernel.Runtime, observer spec.SelfID, seats map[string]spec.DeclaredResident, records []Record) ([]frame, error) {
	capability := spec.ViewCapability{
		CapabilityID: "view.workroom-audit", Holder: observer, Audience: spec.AudienceAuditor,
		AionID: aionID, RunID: runID,
		Scopes: []spec.CapabilityScope{spec.ScopeDiscoverEvents, spec.ScopeReadMetadata, spec.ScopeReadPayloadHash},
	}
	count := 2*len(records) + 1
	frames := make([]frame, 0, count)
	request := kernel.HistoryPageRequest{Limit: pageSize}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := rt.ReadHistoryPage(request)
		if err != nil {
			return nil, err
		}
		end := len(frames) + len(page.Deeds)
		if len(page.Deeds) == 0 || end > count || page.Done != (end == count) {
			return nil, fmt.Errorf("%w: unexpected history extent at deed %d of %d", errInvalidHistory, end, count)
		}
		if len(frames) == 0 {
			genesis := page.Deeds[0].Event
			if genesis.Type != "administration.genesis" {
				return nil, fmt.Errorf("%w: history does not start at genesis", errInvalidHistory)
			}
			capability.GrantedBy = genesis.EventID
		}
		capability.From = spec.LedgerPosition(len(frames) + 1)
		capability.Through = spec.LedgerPosition(end)
		scroll, err := rt.Project(capability)
		if err != nil {
			return nil, err
		}
		if len(scroll.Events) != len(page.Deeds) {
			return nil, fmt.Errorf("%w: projection omitted a deed", errInvalidHistory)
		}
		for i, deed := range page.Deeds {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			index := len(frames)
			projected := scroll.Events[i].Disclosed
			if !matchesProjection(projected, deed.Event, index) || deed.Checkpoint == nil {
				return nil, fmt.Errorf("%w: projection differs at deed %d", errInvalidHistory, index+1)
			}
			if index != 0 {
				v := records[(index-1)/2]
				if !matchesAction(deed, frames[index-1].event, index%2 == 1, seats[v.Who], v) {
					return nil, fmt.Errorf("%w: carved action differs at step %d", errInvalidHistory, v.Seq)
				}
			}
			frames = append(frames, frame{event: projected.EventID, payload: *projected.PayloadHash, state: deed.Checkpoint.StateHash})
		}
		if page.Done {
			if frames[len(frames)-1].state != scroll.StateHash {
				return nil, fmt.Errorf("%w: projection and history have different endpoint states", errInvalidHistory)
			}
			return frames, nil
		}
		request.Cursor = page.Next
	}
}

func matchesProjection(view *spec.DisclosedEvent, event spec.Decree, index int) bool {
	return view != nil && view.PayloadHash != nil && *view.PayloadHash == event.PayloadHash &&
		event.LedgerPosition == spec.LedgerPosition(index+1) && view.LedgerPosition == event.LedgerPosition &&
		view.EventID == event.EventID && view.Type == event.Type && view.WorldTime == event.WorldTime &&
		reflect.DeepEqual(view.Subjects, event.Subjects)
}

func matchesAction(deed chronos.AionDecree, previous spec.EventID, cause bool, seat spec.DeclaredResident, v Record) bool {
	event := deed.Event
	if cause {
		if event.Type != "prayer.resident-will" || deed.Cause != "" || len(deed.Wrote) != 0 {
			return false
		}
	} else if event.Type != "granted" || deed.Cause != previous || !slices.Equal(deed.Wrote, []string{progressPath}) {
		return false
	}
	if event.Origin != spec.OriginResidentWill || event.WorldTime != spec.WorldMoment(v.Seq-1) || len(event.Subjects) != 1 {
		return false
	}
	s := event.Subjects[0]
	if s.SelfID == nil || *s.SelfID != seat.SelfID || s.IncarnationID == nil || *s.IncarnationID != seat.IncarnationID ||
		s.EntityID == nil || *s.EntityID != seat.EntityID {
		return false
	}
	var payload struct{ Prayer spec.Prayer }
	if json.Unmarshal(event.Payload, &payload) != nil {
		return false
	}
	p := payload.Prayer
	if p.RunID != runID || p.RequestedAt != event.WorldTime || p.IntentID != prayerID(v.Seq) || p.VerbID != verb(v) ||
		p.Origin != event.Origin || p.SelfID == nil || *p.SelfID != seat.SelfID || p.IncarnationID == nil ||
		*p.IncarnationID != seat.IncarnationID || p.MindEpochID == nil || *p.MindEpochID != seat.MindEpochID {
		return false
	}
	var action recordedAction
	return json.Unmarshal(p.Payload, &action) == nil && reflect.DeepEqual(action.Record, v)
}
