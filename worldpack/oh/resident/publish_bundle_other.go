//go:build !windows

package resident

import "os"

func bundlePhysicalSpelling(string) bool { return true }

// The destination is a private random child of a newly and exclusively
// created directory, as in the original portable publication path.
func renameBundle(from, to string) error { return os.Rename(from, to) }

func publishKeptRecord(from, to string) error {
	// Link cannot replace the target. Drop the staging name immediately so
	// readers can verify a singly linked record.
	if err := os.Link(from, to); err != nil {
		return err
	}
	return os.Remove(from)
}
