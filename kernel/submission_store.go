package kernel

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// The transport keeps the original envelope next to an owned journal, not in
// it. Each file is the existing SubmissionEnvelope JSON; no derived decision
// is stored here. The journal and its .submissions directory travel together.
func (r *Runtime) submissionPath(requestID string) string {
	stone := r.kernel.stone
	path := stone.WritableJournalPath()
	if path == "" {
		return ""
	}
	_, first := stone.CarvedEventWindow(1, 1)
	if len(first) == 0 {
		return "" // An unbegun runtime cannot accept a submission.
	}
	namespace := string(first[0].EventID) + "/" + string(r.run)
	run := fmt.Sprintf("%x", sha256.Sum256([]byte(namespace)))
	name := fmt.Sprintf("%x.json", sha256.Sum256([]byte(requestID)))
	return filepath.Join(path+".submissions", run, name)
}

func readSubmission(path string) ([]byte, error) {
	if path == "" {
		return nil, nil
	}
	encoded, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("kernel: read saved submission: %w", err)
	}
	return encoded, nil
}

func saveSubmission(path string, encoded []byte) error {
	if path == "" {
		return nil
	}
	if err := installSubmission(path, encoded); err != nil {
		return fmt.Errorf("kernel: save submission before queueing: %w", err)
	}
	return nil
}

func installSubmission(path string, encoded []byte) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	pending, err := os.CreateTemp(directory, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(pending.Name())
	_, writeErr := pending.Write(encoded)
	if writeErr == nil {
		writeErr = pending.Sync()
	}
	if err := errors.Join(writeErr, pending.Close()); err != nil {
		return err
	}
	// Publish the complete envelope without replacing an existing binding.
	return os.Link(pending.Name(), path)
}
