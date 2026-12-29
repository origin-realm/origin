package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/origin-realm/origin/chronos"
	labv1 "github.com/origin-realm/origin/cmd/origin-replay/internal/labcontract"
	labv2 "github.com/origin-realm/origin/cmd/origin-replay/internal/labcontract/v2"
)

const (
	lab1 = labv1.LedgerVersion
	lab2 = labv2.LedgerVersion
)

// These are author records, not world verdicts. Only a single physical shard
// is available. Use its original wire contract without translating between
// versions or implying that the referenced records and artifacts are present.
func (o compatOptions) readLab(dir, version string, r *compatReport) ([]string, error) {
	if o.steps != 0 || o.events != "" || o.resident != "" || o.aion != "" || o.moments != "" {
		return nil, errors.New("lab00 shards are not Realm journals; omit world options")
	}
	const name = "shard.jsonl"
	path := filepath.Join(dir, name)
	seal, err := copyFile(o.source, path)
	if err != nil {
		return nil, err
	}
	r.JournalConversion = unchanged(seal)
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	scan := bufio.NewReaderSize(file, chronos.VERSE_LIMIT_BYTES+1)
	var previous labv1.Digest
	var batch, shard, experiment string
	for n := uint64(1); ; n++ {
		raw, e := scan.ReadSlice('\n')
		if e == io.EOF && len(raw) == 0 {
			break
		}
		if e != nil {
			return nil, fmt.Errorf("line %d: incomplete or oversized lab00 record", n)
		}
		id, position, recordExperiment, err := decodeLabRecord(version, raw[:len(raw)-1])
		if err != nil {
			return nil, fmt.Errorf("line %d: invalid %s record: %w", n, version, err)
		}
		if n == 1 {
			batch, shard, experiment = position.BatchID, position.ShardID, recordExperiment
		}
		if position.BatchID != batch || position.ShardID != shard || recordExperiment != experiment || position.Sequence != n || position.Previous != previous {
			return nil, fmt.Errorf("line %d: need an intact single shard starting at sequence 1", n)
		}
		previous = id
		r.Formats[version]++
	}
	if r.Formats[version] == 0 {
		return nil, errors.New("empty shard")
	}
	r.Checks = append(r.Checks, "lab00 single shard: original version, typed payloads, content IDs and predecessor sequence")
	r.Limitations = append(r.Limitations, "single shard only: does not resolve external record links, check referenced artifact bytes or certify a pinned batch watermark; not converted into a new experiment")
	return []string{name}, nil
}

func decodeLabRecord(version string, raw []byte) (labv1.Digest, labv1.Position, string, error) {
	if version == lab1 {
		entry, err := labv1.DecodeRecord(raw)
		return entry.ID, entry.Meta.Position, "", err
	}
	entry, err := labv2.DecodeRecord(raw)
	return entry.ID, entry.Meta.Position, entry.Meta.ExperimentID, err
}

// Preserve exact receipt comparison for copies that predate typed replay.
// Only the description of the check differed; source and output seals
// must still match, and the shard has already passed the typed decoder.
func labEnvelopeReceipt(r compatReport) compatReport {
	r.Checks = slices.Clone(r.Checks)
	r.Checks[0] = "lab00 single shard: original version, content IDs and predecessor sequence"
	r.Limitations = slices.Clone(r.Limitations)
	r.Limitations[0] = "use the matching hosted-author lab00 contract for typed payloads, semantic dependencies and the pinned batch watermark; not converted into a new experiment"
	return r
}
