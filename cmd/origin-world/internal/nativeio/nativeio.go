// Package nativeio contains the common wire and file checks for local native tools.
package nativeio

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

const NativeRootPattern = "^sha256:[0-9a-f]{64}$"

var namePattern = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,62}$")
var nativeRoot = regexp.MustCompile(NativeRootPattern)

func ValidName(name string) bool { return namePattern.MatchString(name) && filepath.IsLocal(name) }

func ValidNativeRoot(digest string) bool { return nativeRoot.MatchString(digest) }

func DecodeStrict(data []byte, out any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("Accepts exactly one JSON object")
	}
	return nil
}

func WriteNewFile(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		return errors.Join(err, file.Close())
	}
	return errors.Join(file.Sync(), file.Close())
}

// Problem carries the normal local command error envelope without tying a
// CLI-only operation to the entry package's web and engine handlers.
type Problem struct {
	Code, Message, Next string
}

func (p Problem) Error() string { return p.Message }
