package installation

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/nous/resident/supervision"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	manifestName   = "installation-plan.json"
	manifestFormat = "origin-resident-planned-operator/1"
	ownerName      = ".installation-owner"
	creatingName   = ".installation-creating"
)

type installationManifest struct {
	Format     string                  `json:"format"`
	PlanDigest spec.Hash               `json:"plan_digest"`
	Domains    []PlannedDomainIdentity `json:"domains"`
	Digest     spec.Hash               `json:"digest,omitempty"`
}

func sealManifest(plan spec.Hash, domains []PlannedDomainIdentity) (spec.Hash, []byte, error) {
	manifest := installationManifest{Format: manifestFormat, PlanDigest: plan, Domains: domains}
	digest, err := spec.CanonicalDigest(manifest)
	if err != nil {
		return "", nil, err
	}
	manifest.Digest = digest
	raw, err := spec.CanonicalBytes(manifest)
	if len(raw) > maxPlanBytes {
		return "", nil, fmt.Errorf("%w: manifest is too large", supervision.ErrInvalid)
	}
	return digest, raw, err
}

// Expected bytes are freshly generated from the bound plan and include the
// canonical self-seal. Exact equality rejects every alternate encoding and
// any mutation, including a version change with a valid different self-seal.
func matchManifest(path string, expected []byte) error {
	original, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !original.Mode().IsRegular() || original.Size() != int64(len(expected)) {
		return fmt.Errorf("%w: manifest file type or length", supervision.ErrConflict)
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	actual, err := file.Stat()
	if err != nil || !os.SameFile(original, actual) {
		return errors.Join(supervision.ErrConflict, err, file.Close())
	}
	raw, err := io.ReadAll(io.LimitReader(file, int64(len(expected))+1))
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if !bytes.Equal(raw, expected) {
		return fmt.Errorf("%w: bound plan differs from installed manifest", supervision.ErrConflict)
	}
	return nil
}

func writeExclusive(path string, raw []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	return writeAndClose(file, raw)
}

func writeAndClose(file *os.File, raw []byte) error {
	written, err := file.Write(raw)
	if err == nil && written != len(raw) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = file.Sync()
	}
	return errors.Join(err, file.Close())
}

type installationOwner struct {
	path string
	info os.FileInfo
}

func acquireInstallation(directory string, create bool) (installationOwner, error) {
	// This is the trusted local filesystem model, not protection against a
	// concurrent hostile writer substituting paths or file contents.
	for component := directory; ; component = filepath.Dir(component) {
		info, err := os.Lstat(component)
		if err == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
			return installationOwner{}, fmt.Errorf("%w: non-directory or linked component %q", supervision.ErrConflict, component)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return installationOwner{}, err
		}
		if component == filepath.Dir(component) {
			break
		}
	}
	if create {
		if err := os.MkdirAll(directory, 0700); err != nil {
			return installationOwner{}, err
		}
	}
	path := filepath.Join(directory, ownerName)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return installationOwner{}, fmt.Errorf("%w: installation owner: %v", supervision.ErrNotOwner, err)
	}
	info, err := file.Stat()
	if err != nil {
		return installationOwner{}, errors.Join(err, file.Close())
	}
	if err := writeAndClose(file, []byte("Installation owned; no automatic takeover.\n")); err != nil {
		return installationOwner{}, err
	}
	return installationOwner{path: path, info: info}, nil
}

func (owner installationOwner) check() error {
	current, err := os.Lstat(owner.path)
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(owner.info, current) {
		return supervision.ErrNotOwner
	}
	return nil
}

func (owner installationOwner) release() error {
	if err := owner.check(); err != nil {
		return err
	}
	return os.Remove(owner.path)
}

func checkInitialized(directory string) error {
	if _, err := os.Lstat(filepath.Join(directory, creatingName)); err == nil {
		return fmt.Errorf("%w: interrupted installation initialization; original data retained", supervision.ErrHeld)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// prepareInstallation never adopts an unknown tree. The marker stays until all
// domains have been created and closed; a partly bootstrapped plan cannot later
// be mistaken for a complete installation.
func prepareInstallation(directory string, plan resolvedPlan, allowCreate bool) (bool, error) {
	if err := checkInitialized(directory); err != nil {
		return false, err
	}
	path := filepath.Join(directory, manifestName)
	if err := matchManifest(path, plan.manifest); !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if !allowCreate {
		return false, fmt.Errorf("%w: retained cuts require an existing manifest", supervision.ErrConflict)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return false, err
	}
	if len(entries) != 1 || entries[0].Name() != ownerName {
		return false, fmt.Errorf("%w: existing data has no installation manifest", supervision.ErrConflict)
	}
	if err := writeExclusive(filepath.Join(directory, creatingName), []byte(plan.report.ManifestDigest)); err != nil {
		return false, err
	}
	return true, writeExclusive(path, plan.manifest)
}
