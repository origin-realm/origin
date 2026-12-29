package earth

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
)

type v3ClockEvidenceFile struct {
	path string
	file *os.File
	gzip *gzip.Writer
}

// A diagnostic is optional and never goes in the archive it measures.
func newV3ClockEvidenceFile(path, archive string) (*v3ClockEvidenceFile, error) {
	dir, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	archive, err = filepath.EvalSymlinks(archive)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(archive, dir)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("earth clock evidence: choose a file outside the input archive")
	}
	path = filepath.Join(dir, filepath.Base(path))
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return nil, fmt.Errorf("earth clock evidence: destination must not already exist: %s", path)
	}
	file, err := os.CreateTemp(dir, ".earth-clock-evidence-*.tmp")
	if err != nil {
		return nil, err
	}
	packed, err := gzip.NewWriterLevel(file, gzip.BestSpeed)
	if err != nil {
		file.Close()
		os.Remove(file.Name())
		return nil, err
	}
	return &v3ClockEvidenceFile{path: path, file: file, gzip: packed}, nil
}

func (f *v3ClockEvidenceFile) close() {
	if f != nil {
		f.file.Close()
		os.Remove(f.file.Name())
	}
}

func (f *v3ClockEvidenceFile) state(s cloudfallout.State) error {
	if f == nil {
		return nil
	}
	return json.NewEncoder(f.gzip).Encode(encodeV3ClockState(s))
}

func (f *v3ClockEvidenceFile) publish() error {
	if f == nil {
		return nil
	}
	if err := f.gzip.Close(); err != nil {
		return err
	}
	if err := f.file.Sync(); err != nil {
		return err
	}
	if err := f.file.Close(); err != nil {
		return err
	}
	return os.Link(f.file.Name(), f.path) // Atomic no-replace, same directory.
}
