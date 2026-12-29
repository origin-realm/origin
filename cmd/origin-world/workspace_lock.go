package main

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

func ownedModelRequested() bool {
	for _, key := range []string{"ORIGIN_OWNED_MODEL_PORT", "ORIGIN_OWNED_MODEL_PID", "ORIGIN_OWNED_MODEL_ID"} {
		if _, present := os.LookupEnv(key); present {
			return true
		}
	}
	return false
}

func ownedModelNeedsSidecar() error {
	return entry.Invalid("The owned model service requires an explicit local volume and a usable oh executable next to this CLI.")
}

func workspaceWriteError(err error) error {
	if errors.Is(err, os.ErrPermission) {
		return errors.New("The current Windows user does not have write permission for the workspace. Use the account used during installation, or move the portable bundle to a location the current user can write to.")
	}
	return errors.New("Cannot write to the ORIGIN workspace. Check the working folder, available disk space, and write permissions; no other workspace was used.")
}

func workspacePathMatches(want, given string) bool {
	if !filepath.IsAbs(given) {
		return false
	}
	rel, err := filepath.Rel(want, given)
	return err == nil && rel == "."
}

func workspacePathError() error {
	return entry.Invalid("The history or local home selected at launch does not match the workspace; no other workspace was opened.")
}

func acquireWorkspaceLock(path string) (*chronos.Ledger, error) {
	lock, err := chronos.OpenPersistentLedger(path)
	if errors.Is(err, chronos.ErrJournalOwned) {
		return nil, errors.New("An ORIGIN workspace service already holds the lock; stop it before starting the owned model service.")
	}
	if err != nil {
		return nil, workspaceWriteError(err)
	}
	return lock, nil
}
