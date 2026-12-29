package effect

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"

	bridge "github.com/origin-realm/origin/bridge/v1"
)

const (
	journalVersion = "origin.effect.journal/2"
	maxEntry       = 256 << 10
)

type logHeader struct {
	Version    string        `json:"version"`
	Role       string        `json:"role"`
	ReceiverID bridge.Digest `json:"receiver_id,omitempty"`
}

type logEntry struct {
	Kind    string        `json:"kind"`
	Binding Binding       `json:"binding"`
	ID      bridge.Digest `json:"effect_id"`
	Receipt *Receipt      `json:"receipt,omitempty"`
}

type logFile interface {
	io.Reader
	io.Writer
	io.Closer
	Sync() error
}

const (
	logUncertain uint32 = iota + 1
	logClosed
)

type ownedLog struct {
	mu         sync.Mutex
	file       logFile
	state      atomic.Uint32 // zero while open; set on append failure or close
	receiverID bridge.Digest
}

// Open on a trusted, previously created directory. Ownership is held on the
// actual log file for its entire open lifetime.
func openLog(path, role string, create bool, restore func(logEntry) error) (_ *ownedLog, err error) {
	f, err := openOwnedFile(path, create)
	if err != nil {
		if !create && errors.Is(err, os.ErrNotExist) {
			return nil, errors.Join(ErrUnknown, err)
		}
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, f.Close())
		}
	}()
	log := &ownedLog{file: f}
	header := logHeader{Version: journalVersion, Role: role}
	if create {
		if role == "receiver" {
			var entropy [32]byte
			if _, err := rand.Read(entropy[:]); err != nil {
				return nil, err
			}
			header.ReceiverID = bridge.DigestBytes(entropy[:])
		}
		if err := log.append(header); err != nil {
			return nil, err
		}
	} else {
		reader := bufio.NewReaderSize(f, maxEntry)
		first, err := reader.ReadSlice('\n')
		if err != nil || json.Unmarshal(first, &header) != nil || !canonicalLine(first, header) ||
			header.Version != journalVersion || header.Role != role || !header.validIdentity() {
			return nil, fmt.Errorf("%w: invalid %s journal header", ErrUnknown, role)
		}
		if err := recoverLog(reader, header.ReceiverID, restore); err != nil {
			return nil, err
		}
		// A complete visible record can follow an earlier ambiguous Sync.
		// Establish a fresh storage boundary before exposing that record.
		if err := f.Sync(); err != nil {
			return nil, errors.Join(ErrUnknown, err)
		}
	}
	if err := syncParent(path); err != nil {
		return nil, errors.Join(ErrUnknown, err)
	}
	log.receiverID = header.ReceiverID
	return log, nil
}

func (h logHeader) validIdentity() bool {
	if h.Role == "receiver" {
		return h.ReceiverID.Validate() == nil
	}
	return h.ReceiverID == ""
}

func recoverLog(reader *bufio.Reader, receiverID bridge.Digest, restore func(logEntry) error) error {
	for lineNumber := 2; ; lineNumber++ {
		line, err := reader.ReadSlice('\n')
		if err == io.EOF && len(line) == 0 {
			return nil
		}
		var entry logEntry
		if err != nil || json.Unmarshal(line, &entry) != nil || !canonicalLine(line, entry) {
			return fmt.Errorf("%w: invalid or unclosed record at line %d", ErrUnknown, lineNumber)
		}
		id, err := entry.Binding.ID()
		if err != nil || id != entry.ID || (receiverID != "" && receiverID != entry.Binding.ReceiverID) {
			return fmt.Errorf("%w: invalid effect binding at line %d", ErrUnknown, lineNumber)
		}
		if err := restore(entry); err != nil {
			return fmt.Errorf("%w: line %d: %v", ErrUnknown, lineNumber, err)
		}
	}
}

func canonicalLine(wire []byte, value any) bool {
	encoded, err := encodeJournalLine(value)
	return err == nil && bytes.Equal(wire, encoded)
}

func (l *ownedLog) ready(ctx context.Context) error {
	switch l.state.Load() {
	case logClosed:
		return ErrClosed
	case logUncertain:
		return ErrUnknown
	}
	return ctx.Err()
}

func encodeJournalLine(value any) ([]byte, error) {
	wire, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	wire = append(wire, '\n')
	if len(wire) > maxEntry {
		return nil, errors.New("effect: record exceeds journal entry size")
	}
	return wire, nil
}

func checkBindingRecordSizes(binding Binding, id bridge.Digest) error {
	// Commit has the longer of the two permitted terminal decision literals.
	// Use the append codec so both Binding copies, escaping and LF count.
	receipt := Receipt{Binding: binding, EffectID: id, Decision: Commit}
	entries := []logEntry{
		{Kind: "prepared", Binding: binding, ID: id},
		{Kind: "started", Binding: binding, ID: id},
		{Kind: "observed", Binding: binding, ID: id, Receipt: &receipt},
		{Kind: "decision", Binding: binding, ID: id, Receipt: &receipt},
	}
	for _, entry := range entries {
		if _, err := encodeJournalLine(entry); err != nil {
			return fmt.Errorf("%w: %s record: %v", ErrBinding, entry.Kind, err)
		}
	}
	return nil
}

func (l *ownedLog) append(value any) error {
	wire, err := encodeJournalLine(value)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			l.state.Store(logUncertain)
		}
	}()
	n, err := l.file.Write(wire)
	if err != nil {
		return errors.Join(ErrUnknown, err)
	}
	if n != len(wire) {
		return errors.Join(ErrUnknown, io.ErrShortWrite)
	}
	if err := l.file.Sync(); err != nil {
		return errors.Join(ErrUnknown, err)
	}
	committed = true
	return nil
}

func (l *ownedLog) close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	// Stop status reads before the handle can pass ownership to a new opener.
	l.state.Store(logClosed)
	err := l.file.Close()
	l.file = nil
	return err
}
