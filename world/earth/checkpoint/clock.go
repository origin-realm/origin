package checkpoint

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

// MaxClockBytes bounds the independently pinned daily payload and the
// copies of the closed native journals it carries. It is not a run horizon.
const MaxClockBytes = 256 << 20

// ClockPublicationHook is an optional process-interruption test seam. No
// production command installs it.
type ClockPublicationHook func(phase string) error

func ClockPath(dir string, day int) string {
	return filepath.Join(dir, fmt.Sprintf("day-%09d.earth-clock.json", day))
}

// WriteV3 publishes the separate Earth daily capsule format. Its SHA-256 is
// a receipt to retain independently; it is not supplied by the file itself.
// Prepared receives that pin before publication and must not treat it as a
// committed capsule until the final filename exists with those exact bytes.
func WriteV3(dir string, day int, body []byte, prepared func(path, sha256 string) error, hook ClockPublicationHook) (string, error) {
	if err := validateLocation(dir, day); err != nil {
		return "", err
	}
	if len(body) == 0 || len(body) > MaxClockBytes {
		return "", errors.New("earth clock: capsule size out of bounds")
	}
	hash := sha256.Sum256(body)
	pin := hex.EncodeToString(hash[:])
	name := ClockPath(dir, day)
	verify := func() error {
		_, err := ReadV3(name, pin)
		return err
	}
	if err := verify(); err == nil {
		return pin, syncClockDirectory(dir)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("existing Earth clock capsule: %w", err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	call := func(phase string) error {
		if hook == nil {
			return nil
		}
		return hook(phase)
	}
	err := publishImmutable(name, ".earth-clock-*.tmp", func(file *os.File) error {
		middle := len(body) / 2
		if err := writeFull(file, body[:middle]); err != nil {
			return err
		}
		if err := call("mid-write"); err != nil {
			return err
		}
		return writeFull(file, body[middle:])
	}, verify, func() error {
		if prepared != nil {
			if err := prepared(name, pin); err != nil {
				return err
			}
		}
		return call("before-publish")
	})
	if err != nil {
		return "", err
	}
	if err := syncClockDirectory(dir); err != nil {
		return "", err
	}
	if err := call("after-publish"); err != nil {
		return "", err
	}
	if err := verify(); err != nil {
		return "", err
	}
	return pin, nil
}

// ReadV3 checks the exact finalized bytes against a supplied, independent pin
// before the Earth operator reads any state or journal from them.
func ReadV3(name, expectedSHA256 string) ([]byte, error) {
	expected, err := parseDigest("Earth clock capsule", expectedSHA256)
	if err != nil {
		return nil, err
	}
	if info, err := os.Lstat(name); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > MaxClockBytes {
		return nil, errors.New("earth clock: capsule must be a bounded regular file")
	}
	file, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, MaxClockBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > MaxClockBytes || sha256.Sum256(body) != expected {
		return nil, errors.New("earth clock: capsule differs from the expected SHA-256")
	}
	return body, nil
}

func syncClockDirectory(dir string) error {
	// Windows has no portable directory fsync. This follows the existing
	// checkpoint's file sync + same-volume atomic hard-link boundary there.
	if runtime.GOOS == "windows" {
		return nil
	}
	file, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}
