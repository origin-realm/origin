package chronos

import (
	"github.com/origin-realm/origin/proto/spec"
)

// RetainedReading is one retained prefix as a checkpoint fold consumes it:
// how many deeds stand, how many of the caller's selected event types
// stand, the world moment of the last retained deed, and owned echoes of
// the selected deeds one run wrote, in retained order.
//
// Deeds counts every retained deed whatever run wrote it; Counts counts by
// the caller's own event-type names across every run; LastWorldTime is the
// last retained deed's moment and not a maximum; Records holds only the
// named run's deeds whose type the caller requested as an echo. The metadata and
// the slice are one observation: an empty stone answers zeroes and no
// records, and the refusal for an unborn world is the caller's to make.
type RetainedReading struct {
	Deeds         int
	Counts        map[string]int
	LastWorldTime spec.WorldMoment
	Records       []AionDecree
}

// CheckpointSelection separates the types that need owned record echoes
// from the types that only need a count. Both sets are counted across the
// stone, and a type named in both is counted once and can supply an echo.
type CheckpointSelection struct {
	Records   []string
	CountOnly []string
}

// PreparationReading carries the checkpoint and resident observation inputs
// of the same retained prefix. A nil LastCheckpoint means the last deed had
// no checkpoint or that no deed stands.
type PreparationReading struct {
	RetainedReading
	LastCheckpoint *spec.StateCheckpoint
	Percepts       []RetainedPercept

	// Anchor names this capture's exact prefix when it can be continued.
	// Continues means Percepts covers only the deeds after the offered anchor.
	// Otherwise Percepts covers the full prefix.
	Anchor    PreparationAnchor
	Continues bool
}

type preparationDeedSeal struct {
	ordinal int
	seal    spec.Hash
}

// PreparationAnchor is an in-process reference to one sealed retained prefix
// for one resident. It is not a receipt or proof of the resident's memory.
type PreparationAnchor struct {
	stone    *Ledger
	resident spec.SelfID
	epoch    uint64
	revision uint64
	ordinal  int
	seal     spec.Hash
}

// RetainedPercept is one owned observation value associated with its deed.
// A present nil value is retained, just as it would be in a full deed echo.
type RetainedPercept struct {
	EventID spec.EventID
	Value   any
}

// DeedPreparationReading observes one prefix under the ledger's read lock.
// The checkpoint records are selected by run and type, while the named
// resident's percepts include every run, in inscription order. Like Deeds,
// this is a storage reading. A caller that needs verified history owes that
// check separately.
func (l *Ledger) DeedPreparationReading(run spec.RunID, resident spec.SelfID, selected ...string) PreparationReading {
	return l.readDeedPreparation(run, resident, nil, CheckpointSelection{Records: selected})
}

// DeedPreparationSince is the same owned reading, with a percept suffix only
// when the offered anchor still names this resident's immutable prefix. A
// zero or mismatched anchor obtains the full history. Unverified, adopting,
// released or ambiguous storage can still be read as before, without an anchor.
func (l *Ledger) DeedPreparationSince(run spec.RunID, resident spec.SelfID, anchor PreparationAnchor, selected ...string) PreparationReading {
	return l.DeedPreparationSinceFor(run, resident, anchor, CheckpointSelection{Records: selected})
}

// DeedPreparationSinceFor captures the selected checkpoint input, head and
// owned resident percepts from the same prefix as DeedPreparationSince, without
// making record echoes for count-only types.
func (l *Ledger) DeedPreparationSinceFor(run spec.RunID, resident spec.SelfID, anchor PreparationAnchor, selection CheckpointSelection) PreparationReading {
	return l.readDeedPreparation(run, resident, &anchor, selection)
}

func (l *Ledger) readDeedPreparation(run spec.RunID, resident spec.SelfID, anchor *PreparationAnchor, selection CheckpointSelection) PreparationReading {
	l.seal.RLock()
	defer l.seal.RUnlock()

	reading := PreparationReading{RetainedReading: l.checkpointReadingLocked(run, selection)}
	if reading.Deeds != 0 {
		if head := l.deeds[reading.Deeds-1].Checkpoint; head != nil {
			checkpoint := *head
			reading.LastCheckpoint = &checkpoint
		}
	}
	if resident == "" {
		return reading
	}
	first := 0
	if anchor != nil {
		reading.Anchor = l.preparationAnchorLocked(resident)
		if l.continuesPreparationLocked(*anchor, reading.Anchor) {
			reading.Continues = true
			first = anchor.ordinal
		}
	}
	key := string(resident)
	for _, deed := range l.deeds[first:] {
		if _, present := deed.Percepts[key]; !present {
			continue
		}
		// Take the matching value from the same echo as Deeds. The whole
		// percept map is normalized so a map the echo would drop stays absent.
		if value, present := ownedPercepts(deed.Percepts)[key]; present {
			reading.Percepts = append(reading.Percepts, RetainedPercept{EventID: deed.Event.EventID, Value: value})
		}
	}
	return reading
}

func (l *Ledger) preparationAnchorLocked(resident spec.SelfID) PreparationAnchor {
	if len(l.deeds) == 0 || l.released || l.adopting || l.requireVerifiedHistoryLocked() != nil {
		return PreparationAnchor{}
	}
	ordinal := len(l.deeds)
	// This is the existing inscription DeedHash. Storage that cannot earn it
	// still gives the old full reading without creating a continuation.
	seal, err := l.preparationSealLocked(ordinal)
	if err != nil {
		return PreparationAnchor{}
	}
	return PreparationAnchor{
		stone: l, resident: resident, epoch: l.refereeRevision,
		revision: l.historyRevision, ordinal: ordinal, seal: seal,
	}
}

func (l *Ledger) continuesPreparationLocked(previous, current PreparationAnchor) bool {
	if previous.stone != l || current.stone != l || previous.resident != current.resident ||
		previous.epoch != current.epoch || previous.ordinal < 1 || previous.ordinal > current.ordinal ||
		previous.revision > current.revision || previous.revision == 0 || previous.seal == "" {
		return false
	}
	// Aion deeds only enter through retainDeed, where each append advances
	// the revision once. There is no replacement of a retained slot. A
	// different epoch or a revision advance without a deed forces a full read.
	if current.revision-previous.revision != uint64(current.ordinal-previous.ordinal) {
		return false
	}
	if previous.ordinal == current.ordinal {
		return previous.seal == current.seal
	}
	seal, err := l.preparationSealLocked(previous.ordinal)
	return err == nil && seal == previous.seal
}

// preparationSealLocked reads one valid retained ordinal under the ledger's
// lock. A cold or older deed is hashed through the original canonical path.
func (l *Ledger) preparationSealLocked(ordinal int) (spec.Hash, error) {
	if seal := l.recentDeedSealLocked(ordinal); seal != "" {
		return seal, nil
	}
	return spec.CanonicalDigest(l.deeds[ordinal-1])
}

// recentDeedSealLocked answers only an exact retained ordinal using a digest
// already earned by this ledger's live inscription. The caller holds seal.
func (l *Ledger) recentDeedSealLocked(ordinal int) spec.Hash {
	cached := l.preparationSeals[ordinal%len(l.preparationSeals)]
	if cached.ordinal != ordinal {
		return ""
	}
	return cached.seal
}

// CheckpointReading observes the retained prefix once, under the stone's
// own read lock, and answers everything one checkpoint fold needs from it:
// the prefix's extent, the caller's selected types counted across every
// run, and owned copies of the selected deeds this run wrote. Selection is
// the caller's own small set of event-type names, checked directly over
// the retained slice; nothing here decodes a payload, knows a realm policy
// or answers a query. A caller that already holds a reading does not take
// another, which is why this is one call and not four.
func (l *Ledger) CheckpointReading(run spec.RunID, selected ...string) RetainedReading {
	return l.CheckpointReadingFor(run, CheckpointSelection{Records: selected})
}

// CheckpointReadingFor captures the same metadata as CheckpointReading, but
// only the types requested in Records produce owned echoes for this run.
func (l *Ledger) CheckpointReadingFor(run spec.RunID, selection CheckpointSelection) RetainedReading {
	l.seal.RLock()
	defer l.seal.RUnlock()

	return l.checkpointReadingLocked(run, selection)
}

func (l *Ledger) checkpointReadingLocked(run spec.RunID, selection CheckpointSelection) RetainedReading {
	reading := RetainedReading{Counts: make(map[string]int, len(selection.Records)+len(selection.CountOnly))}
	records := make(map[string]struct{}, len(selection.Records))
	for _, eventType := range selection.Records {
		reading.Counts[eventType] = 0
		records[eventType] = struct{}{}
	}
	for _, eventType := range selection.CountOnly {
		reading.Counts[eventType] = 0
	}
	reading.Deeds = len(l.deeds)
	if reading.Deeds == 0 {
		return reading
	}
	reading.LastWorldTime = l.deeds[reading.Deeds-1].Event.WorldTime
	if len(reading.Counts) == 0 {
		return reading
	}
	for index := range l.deeds {
		deed := &l.deeds[index]
		eventType := deed.Event.Type
		if _, watched := reading.Counts[eventType]; !watched {
			continue
		}
		reading.Counts[eventType]++
		if _, copyRecord := records[eventType]; copyRecord && deed.Event.RunID == run {
			// The echo is the stone's own ownership helper: a partial
			// reading still hands out records no caller can reach
			// through the ledger's memory.
			reading.Records = append(reading.Records, echoOfAionDecree(*deed))
		}
	}
	return reading
}
