package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

type referenceMismatch struct {
	line   int
	detail string
}

func (e referenceMismatch) Error() string { return fmt.Sprintf("line %d: %s", e.line, e.detail) }

// Compare physical records before interpreting them. In particular, a clean
// prefix and alternate whitespace can both pass a semantic replay.
func compareReference(source, reference string) (seal spec.Hash, err error) {
	original, err := os.Open(reference)
	if err != nil {
		return "", fmt.Errorf("open reference: %w", err)
	}
	defer original.Close()
	wantInfo, err := original.Stat()
	if err != nil || !wantInfo.Mode().IsRegular() {
		return "", errors.New("-reference must be a regular file")
	}

	err = chronos.WithJournalReadOwnership(source, func() error {
		input, err := os.Open(source)
		if err != nil {
			return err
		}
		defer input.Close()
		info, err := input.Stat()
		if err != nil {
			return err
		}
		if os.SameFile(info, wantInfo) {
			return errors.New("-reference must be a separately retained file, not the journal being checked")
		}
		digest := sha256.New()
		// Bound memory even when a malformed input has no newline.
		got := bufio.NewReaderSize(input, chronos.VERSE_LIMIT_BYTES+3)
		want := bufio.NewReaderSize(original, chronos.VERSE_LIMIT_BYTES+3)
		for line := 1; ; line++ {
			g, ge := got.ReadSlice('\n')
			w, we := want.ReadSlice('\n')
			if ge != nil && ge != io.EOF {
				return fmt.Errorf("line %d: read journal record: %w", line, ge)
			}
			if we != nil && we != io.EOF {
				return fmt.Errorf("line %d: read reference record: %w", line, we)
			}
			switch {
			case len(g) == 0 && len(w) != 0:
				return referenceMismatch{line, "missing journal record (truncated)"}
			case len(w) == 0 && len(g) != 0:
				return referenceMismatch{line, "extra journal record not in reference"}
			case !bytes.Equal(g, w):
				return referenceMismatch{line, "journal bytes differ from reference"}
			case ge == io.EOF && we == io.EOF:
				end, err := original.Stat()
				if err != nil || end.Size() != wantInfo.Size() || !end.ModTime().Equal(wantInfo.ModTime()) {
					return errors.New("reference changed during comparison; use a stopped backup")
				}
				_, _ = digest.Write(w)
				seal = spec.Hash(fmt.Sprintf("sha256:%x", digest.Sum(nil)))
				return nil
			}
			_, _ = digest.Write(w)
		}
	})
	return seal, err
}
