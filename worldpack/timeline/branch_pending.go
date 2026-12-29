package timeline

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

func (fork forkPoint) fingerprint() string {
	raw, _ := json.Marshal(fork) // Only strings and integers.
	return digest(raw)
}

// An interrupted fork is the one uncommitted action reconstructed from a cut
// rather than new caller input. Check the original intent before rewriting
// anything, even when the tail already contains a complete native action.
func checkPendingBranch(dir string, r Rule, c cut) error {
	if !r.modern() || c.Fork == nil || !c.Pending || c.Position != c.Fork.SourcePosition {
		return nil
	}
	found, err := checkPendingBranchPrayer(dir, r, c)
	if err != nil {
		return fmt.Errorf("timeline: step %d: cannot resume pending branch: %w", c.Step, err)
	}
	if !found && c.ForkIntent == "" {
		return fmt.Errorf("timeline: step %d: pending branch has no recorded intent to verify; leave it intact and branch again from the parent", c.Step)
	}
	return nil
}

func checkPendingBranchPrayer(dir string, r Rule, c cut) (bool, error) {
	path := filepath.Join(dir, journalName)
	if err := regularFile(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()

	// Read just the two clock records and the resident's cause. A process
	// interrupted before that cause was fully written has no native request.
	const causeRecords = deedsPerMoment - 1
	const maxRecordBytes = chronos.VERSE_LIMIT_BYTES + 1
	reader := bufio.NewReader(io.NewSectionReader(f, c.Bytes, causeRecords*maxRecordBytes))
	var tail []byte
	for n := 0; n < causeRecords; n++ {
		record, err := reader.ReadBytes('\n')
		if len(record) > maxRecordBytes {
			return false, errors.New("encoded pending branch record is too large")
		}
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		tail = append(tail, record...)
	}
	raw, _, _, err := capture(dir, c, true)
	if err != nil {
		return false, err
	}
	stone, err := chronos.InspectAnchoredJournalBytes(append(raw, tail...))
	if err != nil {
		return false, err
	}
	deeds := stone.DeedsFrom(c.Position)
	if len(deeds) != causeRecords {
		return false, errors.New("pending branch native request is missing")
	}
	cause := deeds[causeRecords-1].Event
	var recorded struct{ Prayer spec.Prayer }
	if err := json.Unmarshal(cause.Payload, &recorded); err != nil {
		return false, err
	}
	moment := spec.WorldMoment((c.Position - 1) / deedsPerMoment)
	expected := prayer(r, moment, c.Fork, nil)
	actual := recorded.Prayer
	if cause.Type != "prayer.resident-will" || cause.WorldTime != moment ||
		actual.IntentID != expected.IntentID || actual.RunID != expected.RunID ||
		actual.Origin != expected.Origin || actual.VerbID != expected.VerbID || actual.RequestedAt != moment ||
		!samePayload(actual.Payload, expected.Payload) {
		return false, errors.New("native request differs in source, cut point or change")
	}
	return true, nil
}
