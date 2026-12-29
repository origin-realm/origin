//go:build (!windows && !linux) || android

package chronos

import "os"

// There is no unlocked or process-local fallback on unqualified platforms.
// Android is named explicitly: GOOS=android satisfies the linux tag and the
// _linux filename rule, and without this the Linux backend would be selected
// for a system nobody here has qualified.
func acquireJournal(path string, create, writable bool) (*ownedJournal, bool, error) {
	return nil, false, &os.PathError{Op: "own journal", Path: path, Err: ErrJournalOwnershipUnsupported}
}
