package dlc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	bridge "github.com/origin-realm/origin/bridge/v1"
)

var (
	ErrArtifactTooLarge       = errors.New("dlc: artifact exceeds archive byte limit")
	ErrArtifactDigestMismatch = errors.New("dlc: artifact bytes do not match their digest")
)

// Archive stores exact bytes by their SHA-256 digests in a trusted local
// directory. Do not modify archived objects outside this API. The filesystem
// must support atomic hard-link creation within the directory.
type Archive struct {
	directory string
	maxBytes  int64
}

// OpenArchive binds an existing directory and an explicit per-object limit.
// It never creates the directory or scans unrelated objects.
func OpenArchive(directory string, maxBytes int64) (*Archive, error) {
	if directory == "" || maxBytes <= 0 {
		return nil, fmt.Errorf("%w: an archive directory and positive byte limit are required", bridge.ErrInvalidWire)
	}
	path, err := filepath.Abs(directory)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: archive root is not a directory", bridge.ErrInvalidWire)
	}
	return &Archive{directory: path, maxBytes: maxBytes}, nil
}

// Put verifies exact bytes before publishing them under digest. The final
// name is never replaced; an existing object is itself verified before Put
// reports success. Cancellation is observed between reads, not within a
// blocked call to the supplied Reader.
func (a *Archive) Put(ctx context.Context, digest bridge.Digest, source io.Reader) error {
	path, err := a.objectPath(digest)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	staging, err := os.CreateTemp(a.directory, ".artifact-*")
	if err != nil {
		return err
	}
	defer os.Remove(staging.Name())
	if err := a.verify(ctx, digest, staging, source); err != nil {
		return errors.Join(err, staging.Close())
	}
	if err := errors.Join(staging.Sync(), staging.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Link(staging.Name(), path); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		existing, err := a.Open(ctx, digest)
		if err != nil {
			return err
		}
		if err := existing.Close(); err != nil {
			return err
		}
	}
	return syncRegistryDirectory(a.directory)
}

// Open verifies the complete named object and returns a read-only handle
// positioned at its first byte. It is a custody lookup, not proof of registry
// approval; a retained cut may name exact bytes after revocation.
func (a *Archive) Open(ctx context.Context, digest bridge.Digest) (_ *os.File, err error) {
	path, err := a.objectPath(digest)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: archived object is not a regular file", bridge.ErrInvalidWire)
	}
	if info.Size() > a.maxBytes {
		return nil, ErrArtifactTooLarge
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, file.Close())
		}
	}()
	if err := a.verify(ctx, digest, io.Discard, file); err != nil {
		return nil, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return file, nil
}

// ArtifactContent contains verified module and engine-build identity bytes.
// Engine is the object named by Artifact.Engine, not an implicitly selected
// platform executable.
type ArtifactContent struct {
	Module *os.File
	Engine *os.File
}

// Close releases both verified read handles.
func (content ArtifactContent) Close() error {
	return errors.Join(content.Module.Close(), content.Engine.Close())
}

// OpenArtifact looks up the exact typed pair in an approved or activated
// registry entry and opens both archived objects. Approval is evaluated at
// the registry lookup; it does not prove byte availability or grant ongoing
// authority under a later registry revision.
func (a *Archive) OpenArtifact(ctx context.Context, registry *Registry, generation bridge.Digest, artifact Artifact) (ArtifactContent, error) {
	if err := a.requireInitialized(); err != nil {
		return ArtifactContent{}, err
	}
	if registry == nil {
		return ArtifactContent{}, fmt.Errorf("%w: artifact registry is required", bridge.ErrInvalidWire)
	}
	entry, _, err := registry.Lookup(ctx, generation)
	if err != nil {
		return ArtifactContent{}, err
	}
	if (entry.Stage != Approved && entry.Stage != Activated) || !slices.Contains(entry.Artifacts, artifact) {
		return ArtifactContent{}, fmt.Errorf("%w: artifact pair is not approved for generation %s", bridge.ErrConflict, generation)
	}
	module, err := a.Open(ctx, artifact.Module)
	if err != nil {
		return ArtifactContent{}, fmt.Errorf("dlc: open module: %w", err)
	}
	engine, err := a.Open(ctx, artifact.Engine)
	if err != nil {
		return ArtifactContent{}, errors.Join(fmt.Errorf("dlc: open engine identity: %w", err), module.Close())
	}
	return ArtifactContent{Module: module, Engine: engine}, nil
}

func (a *Archive) requireInitialized() error {
	if a == nil || !filepath.IsAbs(a.directory) || a.maxBytes <= 0 {
		return fmt.Errorf("%w: artifact archive is not initialized; use OpenArchive", bridge.ErrInvalidWire)
	}
	return nil
}

func (a *Archive) objectPath(digest bridge.Digest) (string, error) {
	if err := a.requireInitialized(); err != nil {
		return "", err
	}
	if err := digest.Validate(); err != nil {
		return "", err
	}
	return filepath.Join(a.directory, string(digest)[len("sha256:"):]), nil
}

func (a *Archive) verify(ctx context.Context, digest bridge.Digest, dest io.Writer, source io.Reader) error {
	hash := sha256.New()
	reader := archiveReader{ctx: ctx, Reader: source}
	n, err := io.Copy(io.MultiWriter(dest, hash), io.LimitReader(reader, a.maxBytes))
	if err != nil {
		return err
	}
	if n == a.maxBytes {
		// Read at most one more byte without ever writing it to staging.
		if _, err := io.CopyN(io.Discard, reader, 1); err != io.EOF {
			if err != nil {
				return err
			}
			return ErrArtifactTooLarge
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if got := bridge.Digest("sha256:" + hex.EncodeToString(hash.Sum(nil))); got != digest {
		return fmt.Errorf("%w: expected %s, got %s", ErrArtifactDigestMismatch, digest, got)
	}
	return nil
}

type archiveReader struct {
	ctx context.Context
	io.Reader
}

func (r archiveReader) Read(data []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(data)
}
