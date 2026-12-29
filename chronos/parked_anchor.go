package chronos

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/proto/spec"
)

// ParkedAnchoredJournal is a single-use claim to reopen a clean, verified
// writer. It holds no descriptor and grants no ownership until Reopen succeeds.
type ParkedAnchoredJournal struct {
	ledger *Ledger
	path   string
	info   os.FileInfo
	cut    JournalEvidence
}

// ParkAnchoredJournal syncs and closes an anchored writer exactly as Release
// does. A later explicit Release also discards the claim to reopen it.
func (l *Ledger) ParkAnchoredJournal(cut JournalEvidence) (*ParkedAnchoredJournal, error) {
	l.seal.Lock()
	defer l.seal.Unlock()
	if err := l.requireVerifiedHistoryLocked(); err != nil {
		return nil, err
	}
	file := l.anchoredFile
	if l.adopting || l.released || !l.liveHistory || file == nil || l.journal != file {
		return nil, fmt.Errorf("chronos: parking requires a live anchored writer")
	}
	if l.prefix.end != cut.Bytes || len(l.prefix.roots) == 0 ||
		spec.Hash(fmt.Sprintf("sha256:%x", l.prefix.roots[len(l.prefix.roots)-1])) != cut.SHA256 {
		return nil, fmt.Errorf("%w: writer does not match the published cut", ErrJournalChanged)
	}
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() != cut.Bytes {
		return nil, fmt.Errorf("%w: writer size does not match the published cut", ErrJournalChanged)
	}
	if err := l.releaseLocked(); err != nil {
		return nil, err
	}
	parked := &ParkedAnchoredJournal{ledger: l, path: file.Name(), info: info, cut: cut}
	l.parked = parked
	return parked, nil
}

// Reopen takes exclusive ownership from scratch and compares the entire
// physical prefix on that descriptor, before granting any write authority.
// A different file must cold-open; a changed prefix must not be appended to.
func (p *ParkedAnchoredJournal) Reopen(path string) (_ *Ledger, err error) {
	if p == nil || p.ledger == nil {
		return nil, nil
	}
	l := p.ledger
	l.seal.Lock()
	defer l.seal.Unlock()
	if l.parked != p {
		return nil, nil
	}
	l.parked = nil
	path, err = filepath.Abs(path)
	if err != nil || path != p.path {
		return nil, err
	}
	file, _, err := acquireJournal(path, false, true)
	if err != nil {
		return nil, err
	}
	retained := false
	defer func() {
		if !retained {
			err = closeJournalFailure(file, err)
		}
	}()
	before, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if err := checkOwnedPath(path, before); err != nil {
		return nil, err
	}
	if !os.SameFile(p.info, before) {
		return nil, nil
	}
	if before.Size() != p.cut.Bytes {
		return nil, fmt.Errorf("%w: size differs from the published cut", ErrJournalChanged)
	}
	hash := sha256.New()
	count, err := io.Copy(hash, io.NewSectionReader(file, 0, p.cut.Bytes))
	if err != nil {
		return nil, err
	}
	after, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if err := checkOwnedPath(path, after); err != nil {
		return nil, err
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) ||
		count != p.cut.Bytes || spec.Hash(fmt.Sprintf("sha256:%x", hash.Sum(nil))) != p.cut.SHA256 {
		return nil, fmt.Errorf("%w: bytes differ from the published cut", ErrJournalChanged)
	}
	l.journal, l.anchoredFile, l.released = file, file, false
	retained = true
	return l, nil
}

func checkOwnedPath(path string, info os.FileInfo) error {
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !current.Mode().IsRegular() || !os.SameFile(info, current) {
		return fmt.Errorf("%w: path does not name the owned file", ErrJournalChanged)
	}
	return nil
}
