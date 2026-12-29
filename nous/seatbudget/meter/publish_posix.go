//go:build !windows

package meter

import (
	"errors"
	"os"
	"path/filepath"
)

func publishBudgetFile(from, to string) error {
	// All users create a record only while holding the account lock.
	if err := os.Rename(from, to); err != nil {
		return err
	}
	for dir := filepath.Dir(to); ; dir = filepath.Dir(dir) {
		f, err := os.Open(dir)
		if err != nil {
			return err
		}
		if err := errors.Join(f.Sync(), f.Close()); err != nil {
			return err
		}
		if filepath.Dir(dir) == dir {
			return nil
		}
	}
}
