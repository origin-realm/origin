package kernel

import (
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

// historyIndex is a derived view of the retained stone, not a source of
// authority. A shared stone contributes every run's deeds in inscription order.
type historyIndex struct {
	stone        *chronos.Ledger
	folded       int
	last         spec.EventID
	lastMoment   spec.WorldMoment
	foldSeal     spec.Hash
	checkpoint   checkpointFold
	badFold      *chronos.AionDecree
	draws        map[spec.StreamID]uint64
	drawsAll     uint64
	firstBadDraw spec.EventID
	auditByCause map[spec.EventID]spec.EventID
	adjudicated  map[spec.PrayerID]indexedAdjudication
	wills        []rootWill
	awaiting     map[spec.EventID]int
}

type indexedAdjudication struct {
	granted   bool
	retriesOf spec.PrayerID
	eventID   spec.EventID
}

type rootWill struct {
	will       spec.EventID
	commitment spec.EventID
}

// refreshHistory requires historyMu. It folds one owned suffix, so even when a
// sibling appends, each answer describes a single captured prefix. A cold
// resume swaps the stone, not the indexing rules.
func (k *Kernel) refreshHistory() *historyIndex {
	index := &k.history
	if index.stone != k.stone || index.foldSeal != k.realm.ContentHash() ||
		index.checkpoint.run != k.run || !index.prefixStands() {
		rules, seal := k.checkpointRulesAndSeal()
		*index = historyIndex{
			stone:        k.stone,
			foldSeal:     seal,
			checkpoint:   newCheckpointFold(rules, k.run),
			draws:        make(map[spec.StreamID]uint64),
			auditByCause: make(map[spec.EventID]spec.EventID),
			adjudicated:  make(map[spec.PrayerID]indexedAdjudication),
			awaiting:     make(map[spec.EventID]int),
		}
	}
	for _, deed := range index.stone.DeedsFrom(index.folded) {
		index.fold(deed)
	}
	return index
}

func (index *historyIndex) prefixStands() bool {
	if index.folded == 0 {
		return true
	}
	position := spec.LedgerPosition(index.folded)
	_, events := index.stone.CarvedEventWindow(position, position)
	return len(events) == 1 && events[0].EventID == index.last
}

func (index *historyIndex) fold(deed chronos.AionDecree) {
	event := deed.Event
	if index.badFold == nil && index.checkpoint.advance(deed) != nil {
		// DeedsFrom hands us an owned echo. Remember the first failing
		// deed, not the mutable JSON error a caller could unwrap.
		index.badFold = &deed
	}
	switch event.Type {
	case "entropy.drawn":
		index.drawsAll++
		if _, seen := index.auditByCause[deed.Cause]; !seen {
			index.auditByCause[deed.Cause] = event.EventID
		}
		var payload spec.EntropyDrawnEvent
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			if index.firstBadDraw == "" {
				index.firstBadDraw = event.EventID
			}
		} else {
			index.draws[payload.Lot.Request.StreamID]++
		}
	case "granted", "denied":
		var echo struct {
			Prayer spec.Prayer `json:"prayer"`
		}
		if json.Unmarshal(event.Payload, &echo) == nil && echo.Prayer.IntentID != "" {
			if _, seen := index.adjudicated[echo.Prayer.IntentID]; !seen {
				index.adjudicated[echo.Prayer.IntentID] = indexedAdjudication{
					granted: event.Type == "granted", retriesOf: echo.Prayer.RetriesOf, eventID: event.EventID,
				}
			}
		}
	}
	if pending, found := index.awaiting[deed.Cause]; found {
		index.wills[pending].commitment = event.EventID
		delete(index.awaiting, deed.Cause)
	}
	if event.Type == "prayer.resident-will" && event.Origin == spec.OriginResidentWill && len(event.CausalParents) == 0 {
		index.awaiting[event.EventID] = len(index.wills)
		index.wills = append(index.wills, rootWill{will: event.EventID})
	}
	index.folded++
	index.last = event.EventID
	index.lastMoment = event.WorldTime
}

func (k *Kernel) adjudicationEvent(intentID spec.PrayerID) spec.EventID {
	k.historyMu.Lock()
	defer k.historyMu.Unlock()

	return k.refreshHistory().adjudicated[intentID].eventID
}

func (k *Kernel) checkpointSnapshot() checkpointSnapshot {
	k.historyMu.Lock()
	defer k.historyMu.Unlock()

	index := k.refreshHistory()
	snapshot := checkpointSnapshot{
		stone: index.stone, seal: index.foldSeal, deeds: index.folded,
		entropy: index.drawsAll, lastMoment: index.lastMoment,
		fold: index.checkpoint.clone(),
	}
	if index.badFold != nil {
		snapshot.err = snapshot.fold.advance(*index.badFold)
	}
	return snapshot
}

func (k *Kernel) residentRootClaims(claims map[spec.EventID]spec.CausalRoot) error {
	k.historyMu.Lock()
	defer k.historyMu.Unlock()

	for _, root := range k.refreshHistory().wills {
		if root.commitment == "" {
			return fmt.Errorf("kernel: resident will %s has no committed consequence", root.will)
		}
		claims[root.will] = spec.CausalRoot{
			EventID: root.will, Class: spec.RootResidentWill,
			Provenance: string(root.commitment),
		}
	}
	return nil
}
