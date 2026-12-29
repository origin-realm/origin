package kernel

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

// InspectArchivedMomentLinks checks physical links to saved control-cut IDs,
// newest first. No replay authority is implied. The installed host must still
// run InspectManagedReceipts to verify inputs, outcomes, clocks and rules.
func InspectArchivedMomentLinks(moments, world io.Reader, stone *chronos.Ledger, ids []spec.Hash) error {
	return inspectArchivedMomentLinks(moments, world, stone, ids, true)
}

// InspectArchivedMomentPair is for stand-alone kernel journals, not runs
// governed by an authority journal. It verifies pairing, not the original
// policy or authority. Never use this in place of InspectManagedReceipts.
func InspectArchivedMomentPair(moments, world io.Reader, stone *chronos.Ledger) error {
	return inspectArchivedMomentLinks(moments, world, stone, nil, false)
}

func inspectArchivedMomentLinks(moments, world io.Reader, stone *chronos.Ledger, ids []spec.Hash, withAuthority bool) error {
	if stone == nil || stone.Count() != 0 || stone.DeedCount() == 0 {
		return errors.New("missing or mixed archived world")
	}
	head, _ := stone.HeadDeed()
	// Compare *physical* prefixes, not re-encoded events. Do not manufacture
	// a verified PrefixAnchor for a world whose runtime is unavailable.
	rows, frames := bufio.NewReader(world), bufio.NewReader(moments)
	hash := sha256.New()
	var pos spec.LedgerPosition
	var last chronos.PrefixAnchor
	match := func(anchor chronos.PrefixAnchor) bool {
		if anchor.Position < pos || anchor.Position == 0 || uint64(anchor.Position) > uint64(stone.DeedCount()) {
			return false
		}
		for pos < anchor.Position {
			raw, e := rows.ReadBytes('\n')
			if e != nil {
				return false
			}
			var record struct {
				Aion struct {
					Event struct {
						Hash spec.Hash `json:"payload_hash"`
					} `json:"event"`
				} `json:"aion"`
			}
			if json.Unmarshal(raw, &record) != nil {
				return false
			}
			hash.Write(raw)
			pos++
			last = chronos.PrefixAnchor{Position: pos, PayloadDigest: record.Aion.Event.Hash, PrefixRoot: spec.Hash(fmt.Sprintf("sha256:%x", hash.Sum(nil)))}
		}
		return anchor == last
	}
	var open *FrozenMoment
	started := false
	for n := 1; ; n++ {
		line, e := readMomentLine(frames)
		if e == io.EOF && len(line) == 0 {
			break
		}
		if e != nil || len(line) > chronos.VERSE_LIMIT_BYTES {
			return fmt.Errorf("moments.v1.jsonl line %d: incomplete or oversized", n)
		}
		var frame momentFrame
		if e := json.Unmarshal(line, &frame); e != nil {
			return fmt.Errorf("moments.v1.jsonl line %d: %w", n, e)
		}
		encoded, e := encodeMomentFrame(frame)
		if e == nil && !bytes.Equal(encoded, line) {
			return fmt.Errorf("moments.v1.jsonl line %d: not a version 1 record", n)
		}
		if e != nil {
			return fmt.Errorf("moments.v1.jsonl line %d: %w", n, e)
		}
		switch {
		case n == 1:
			if frame.Kind != "found" || frame.Run != head.Event.RunID || frame.Aion != head.Event.AionContentHash || frame.Found == nil || frame.Found.Position != 1 || !match(*frame.Found) {
				return errors.New("moment birth does not bind this journal")
			}
		case frame.Kind == "open" && open == nil && frame.Open != nil && frame.Open.Prior == last:
			id, err := managedOpenID(head.Event.RunID, head.Event.AionContentHash, *frame.Open)
			if err != nil || id != frame.Open.ID {
				return fmt.Errorf("moments.v1.jsonl line %d: plan ID mismatch", n)
			}
			open = frame.Open
		case frame.Kind == "started" && open != nil && !started && frame.ID == open.ID:
			started = true
		case frame.Kind == "ack" && started && frame.Ack != nil:
			ack := frame.Ack
			if withAuthority {
				if len(ids) == 0 || ack.ID != ids[len(ids)-1] {
					return fmt.Errorf("moments.v1.jsonl line %d: no matching authority settlement", n)
				}
				ids = ids[:len(ids)-1]
			}
			if ack.ID != open.ID || !ack.Final || ack.Moment != open.Moment || ack.Completeness != MomentComplete || !match(ack.Anchor) {
				return fmt.Errorf("moments.v1.jsonl line %d: inconsistent settlement", n)
			}
			started = false
			open = nil
		default:
			return fmt.Errorf("moments.v1.jsonl line %d: unexpected transition", n)
		}
	}
	if len(ids) != 0 || open != nil || int(pos) != stone.DeedCount() {
		return errors.New("archive has a held or mismatched world cut")
	}
	return nil
}
