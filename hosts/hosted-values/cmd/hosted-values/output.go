package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type snapshotOutputs struct {
	history *os.File
	state   *os.File
}

// Inspect actual directory identities: a junction need not be expanded by
// EvalSymlinks, and an absent leaf can still lie inside the reserved directory.
func inputOutsideDirectory(directory os.FileInfo, input string) error {
	path, err := filepath.Abs(input)
	if err != nil {
		return err
	}
	for {
		if info, err := os.Stat(path); err == nil {
			// On Windows SameFile can hide a deferred FileID lookup error as
			// false. Require identity to be available before judging distinction.
			if !os.SameFile(info, info) {
				return fmt.Errorf("cannot establish filesystem identity for %q", path)
			}
			if os.SameFile(directory, info) {
				return fmt.Errorf("output directory must not contain package or journal: %q", input)
			}
		} else if !os.IsNotExist(err) {
			return err
		} else {
			// Stat can report a missing target for an existing unresolved entry.
			// Only a genuinely absent component permits the ancestor walk.
			if _, err := os.Lstat(path); err == nil {
				return fmt.Errorf("cannot resolve existing input path %q", path)
			} else if !os.IsNotExist(err) {
				return err
			}
		}
		parent := filepath.Dir(path)
		if parent == path {
			return nil
		}
		path = parent
	}
}

func distinctInputs(packagePath, journalPath string) error {
	if packagePath == "" {
		return nil
	}
	pack, err := os.Stat(packagePath)
	if err != nil {
		return err
	}
	journal, err := os.Stat(journalPath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil && os.SameFile(pack, journal) {
		return errors.New("package and journal must be distinct files")
	}
	return nil
}

func reserveSnapshots(directory, packagePath, journalPath string) (*snapshotOutputs, error) {
	if directory == "" {
		return nil, nil
	}
	// Existing directories, files and links confer no ownership. Only after
	// exclusive creation can the new directory's actual identity be compared.
	if err := os.Mkdir(directory, 0700); err != nil {
		return nil, err
	}
	ownedDirectory, err := os.Stat(directory)
	if err != nil {
		return nil, err
	}
	if !os.SameFile(ownedDirectory, ownedDirectory) {
		return nil, fmt.Errorf("cannot establish output directory identity for %q", directory)
	}
	for _, input := range []string{packagePath, journalPath} {
		if input == "" {
			continue
		}
		if err := inputOutsideDirectory(ownedDirectory, input); err != nil {
			return nil, err
		}
	}
	// Containment refusal leaves only this owned empty directory. No snapshot
	// file or journal may be opened before every input's ancestors are checked.
	return openSnapshotFiles(directory)
}

func openSnapshotFiles(directory string) (*snapshotOutputs, error) {
	outputs := &snapshotOutputs{}
	var err error
	outputs.history, err = os.OpenFile(filepath.Join(directory, "history.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	outputs.state, err = os.OpenFile(filepath.Join(directory, "state.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, errors.Join(err, outputs.close())
	}
	return outputs, nil
}

func (outputs *snapshotOutputs) close() error {
	if outputs == nil {
		return nil
	}
	var failure error
	for _, file := range []*os.File{outputs.history, outputs.state} {
		if file != nil {
			failure = errors.Join(failure, file.Close())
		}
	}
	outputs.history, outputs.state = nil, nil
	return failure
}

func (outputs *snapshotOutputs) write(history, state []byte) error {
	if outputs == nil {
		return nil
	}
	if _, err := outputs.history.Write(history); err != nil {
		return err
	}
	if _, err := outputs.state.Write(state); err != nil {
		return err
	}
	return outputs.close()
}
