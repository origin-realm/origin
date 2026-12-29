//go:build linux && !android

package chronos

import (
	"errors"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"
)

// Android satisfies the linux build tag and the _linux filename rule, so it is
// excluded here by name: this backend is qualified only for the Linux systems
// actually executed, and an unqualified GOOS takes the refusal fallback rather
// than an unmeasured flock.

// flock belongs to this open file description, not to a process or pathname.
// Separate opens collide even within one process. A fork can briefly pin
// the description after Close, until the child reaches exec (close-on-exec).
func acquireJournal(path string, create, writable bool) (*ownedJournal, bool, error) {
	flags := os.O_RDONLY | syscall.O_NONBLOCK
	if writable {
		flags = os.O_RDWR | syscall.O_NONBLOCK
	}
	var file *os.File
	var err error
	created := false
	if create {
		file, err = os.OpenFile(path, flags|os.O_CREATE|os.O_EXCL, 0644)
		created = err == nil
		if errors.Is(err, os.ErrExist) {
			file, err = os.OpenFile(path, flags, 0644)
		}
	} else {
		file, err = os.OpenFile(path, flags, 0644)
	}
	if err != nil {
		return nil, false, err
	}
	info, err := statJournal(file)
	if err != nil {
		return nil, false, errors.Join(err, file.Close())
	}
	stat := info.Sys().(*syscall.Stat_t)
	key := journalFileID{device: uint64(stat.Dev), inode: uint64(stat.Ino)}
	if err := lockJournal(int(file.Fd()), key, writable); err != nil {
		if errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EOPNOTSUPP) {
			err = errors.Join(ErrJournalOwnershipUnsupported, err)
		}
		err = &os.PathError{Op: "own journal", Path: path, Err: err}
		return nil, false, errors.Join(err, file.Close())
	}
	owned := &ownedJournal{
		File: file,
		beforeClose: sync.OnceFunc(func() {
			forgetJournalOwner(key, writable)
		}),
	}
	// If an opener abandons the handle, forget its diagnostic entry while
	// leaving os.File's own lifetime and descriptor finalizer intact.
	runtime.SetFinalizer(owned, func(f *ownedJournal) { f.beforeClose() })
	return owned, created, nil
}

type journalFileID struct {
	device uint64
	inode  uint64
}

type journalOwners struct {
	writer  bool
	readers int
}

// This table only diagnoses live handles in this process (including aliases).
// It never admits an opener: flock on the opened descriptor is the authority
// for both local and cross-process ownership.
var localJournalOwners = struct {
	sync.Mutex
	files map[journalFileID]journalOwners
}{files: make(map[journalFileID]journalOwners)}

func tryJournalLock(fd, mode int, key journalFileID, writable bool, deadline time.Time) error {
	localJournalOwners.Lock()
	defer localJournalOwners.Unlock()

	owners := localJournalOwners.files[key]
	// Only a conflict from an attempt made after the deadline can time out.
	// Sampling after flock could misclassify a conflict observed before a
	// scheduling pause, during which the lock may have been released.
	expired := !time.Now().Before(deadline)
	err := syscall.Flock(fd, mode|syscall.LOCK_NB)
	if err == syscall.EWOULDBLOCK {
		if owners.writer || writable && owners.readers != 0 {
			return errors.Join(ErrJournalOwned, err)
		}
		if expired {
			return errors.Join(ErrJournalLockTimeout, err)
		}
	}
	if err != nil {
		return err
	}
	if writable {
		owners.writer = true
	} else {
		owners.readers++
	}
	localJournalOwners.files[key] = owners
	return nil
}

func lockJournal(fd int, key journalFileID, writable bool) error {
	mode := syscall.LOCK_SH
	if writable {
		mode = syscall.LOCK_EX
	}
	deadline := time.Now().Add(time.Second)
	return waitJournalLock(deadline, func() error {
		return tryJournalLock(fd, mode, key, writable, deadline)
	})
}

func waitJournalLock(deadline time.Time, tryLock func() error) error {
	const retryInterval = 5 * time.Millisecond
	for {
		err := tryLock()
		if err != syscall.EWOULDBLOCK {
			return err
		}
		// The deadline bounds waiting, not the final nonblocking probe.
		time.Sleep(min(retryInterval, time.Until(deadline)))
	}
}

// Once a handle starts closing, its remaining kernel lock is no longer
// evidence of a live local owner. The close still releases the native lock;
// nothing unlocks the descriptor while its caller can use it.
func forgetJournalOwner(key journalFileID, writable bool) {
	localJournalOwners.Lock()
	defer localJournalOwners.Unlock()

	owners := localJournalOwners.files[key]
	if writable {
		owners.writer = false
	} else {
		owners.readers--
	}
	if !owners.writer && owners.readers == 0 {
		delete(localJournalOwners.files, key)
	} else {
		localJournalOwners.files[key] = owners
	}
}
