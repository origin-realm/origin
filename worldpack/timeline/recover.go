package timeline

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/origin-realm/origin/chronos"
)

// VerifyRunPrefix replays the selected modern history without changing it.
// A validated pending advance can leave an uncommitted suffix; neither that
// suffix nor a pending fork is admitted as committed history.
func (s *Session) VerifyRunPrefix(dir string) (string, error) {
	if s.legacyV1 || !s.rule.modern() {
		return "", errors.New("timeline: checked recovery needs a modern native rule")
	}
	if err := s.check(dir, 0); err != nil {
		return "", err
	}
	view, err := s.verifySelectedPath(dir, make(map[string]bool), false, nil, true)
	if err != nil {
		return "", err
	}
	return view.history.Digest, nil
}

// Both the read-only preflight and the eventual writer use these checks.
// The caller must also replay the committed bytes with its selected law.
func checkedInterruptedPrefix(dir string, c cut, marker []byte) ([]byte, error) {
	if c.Position == 0 {
		return nil, errors.New("timeline: interrupted history has no committed genesis to verify")
	}
	layout, err := recoveryCutRule(c, marker)
	if err != nil {
		return nil, err
	}
	prefix, tail, err := checkRecoveryJournal(dir, c, layout)
	if err != nil {
		return nil, err
	}
	// A torn final record never enters replay. A fully written JSON record
	// missing only its newline can still be checked as a complete record.
	end := bytes.LastIndexByte(tail, '\n') + 1
	complete := tail[:end]
	if fragment := tail[end:]; len(fragment) != 0 {
		header := []byte("{\"v\":3,")
		if !bytes.HasPrefix(header, fragment) && !bytes.HasPrefix(fragment, header) {
			return nil, errors.New("timeline: incomplete pending record does not start with the native record header")
		}
		var record json.RawMessage
		switch err := json.NewDecoder(bytes.NewReader(fragment)).Decode(&record); {
		case err == nil && json.Valid(fragment):
			complete = append(bytes.Clone(tail), '\n')
			if err := checkRecoveryTail(complete, c, layout); err != nil {
				return nil, err
			}
		case errors.Is(err, io.ErrUnexpectedEOF):
			// Only the complete records can be checked against the journal.
		default:
			return nil, errors.New("timeline: invalid JSON in incomplete pending record")
		}
	}
	if len(complete) != 0 {
		raw := append(prefix, complete...)
		stone, err := chronos.InspectAnchoredJournalBytes(raw)
		if err == nil {
			err = chronos.CheckAionJournalEncoding(raw, stone.DeedsFrom(0))
		}
		if err != nil {
			return nil, fmt.Errorf("timeline: invalid native record in pending advance: %w", err)
		}
	}
	return prefix, nil
}

// RecoverInterrupted archives and removes only the uncommitted bytes of one
// publication. It never initializes a timeline or accepts a changed prefix.
// Callers still need to Verify with the appropriate rule before using it.
func RecoverInterrupted(dir string) error {
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return withWriter(dir, func() error {
		var c cut
		marker, err := readCutBytes(dir, &c)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		rule, err := recoveryCutRule(c, marker)
		var prefix, tail []byte
		if err == nil {
			prefix, tail, err = checkRecoveryJournal(dir, c, rule)
		}
		if err != nil {
			return fmt.Errorf("timeline: step %d: refusing interrupted recovery: %w", c.Step, err)
		}
		if !c.Pending {
			return nil
		}
		if err := archiveAndTruncate(dir, c, marker, prefix, tail); err != nil {
			return fmt.Errorf("timeline: step %d: %w", c.Step, err)
		}
		c.Pending = false
		return saveCut(dir, c)
	})
}
