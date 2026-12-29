package resident

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/worldpack/timeline"
)

// PublishBundle builds in a private sibling of a new absolute destination and
// publishes the result as a single random child of that destination. The
// caller authorizes the explicit sources and verifies the staged contents in
// build. Publication itself does not inspect their contents or discover sources.
func PublishBundle(destination string, sources []string, build func(stage string) error) (string, error) {
	if build == nil {
		return "", errors.New("No entry point was specified for building the copy")
	}
	if len(sources) == 0 {
		return "", errors.New("Specify at least one explicitly authorized source directory")
	}
	dst, err := cleanBundlePath(destination)
	if err != nil || !filepath.IsLocal(filepath.Base(dst)) {
		return "", errors.New("The destination must be a new, absolute local directory")
	}
	parent, err := bundleDirectoryAt(filepath.Dir(dst))
	if err != nil {
		return "", fmt.Errorf("The destination's parent must be an existing ordinary local directory: %w", err)
	}
	origins, err := bundleSources(sources, parent.path, dst)
	if err != nil {
		return "", err
	}
	if err := requireBundlePathAbsent(dst); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(parent.path, ".origin-bundle-")
	if err != nil {
		return "", fmt.Errorf("Could not create a staging directory alongside the destination: %w", err)
	}
	staging, err := bundleDirectoryAt(stage)
	if err != nil {
		return "", err
	}
	defer func() {
		if parent.unchanged() && staging.unchanged() {
			_ = os.RemoveAll(staging.path) // Only the private staging root we created and still own.
		}
	}()

	if err := build(staging.path); err != nil {
		return "", err
	}
	for _, origin := range origins {
		if !origin.unchanged() {
			return "", errors.New("A source directory changed during copying; nothing was published")
		}
	}
	if !parent.unchanged() || !staging.unchanged() {
		return "", errors.New("The destination's parent or staging directory changed; nothing was published")
	}
	if err := os.Mkdir(dst, 0700); err != nil {
		return "", fmt.Errorf("Could not create the new destination exclusively; nothing will be overwritten: %w", err)
	}
	holder, err := bundleDirectoryAt(dst)
	if err != nil {
		return "", err
	}
	published := filepath.Join(dst, strings.TrimPrefix(filepath.Base(staging.path), "."))
	if err := moveBundle(staging, parent, holder, published); err != nil {
		if parent.unchanged() && holder.unchanged() {
			_ = os.Remove(dst) // Only the new outer container, and only if it is empty.
		}
		return "", err
	}
	return published, nil
}

func moveBundle(staging, parent, holder bundleDirectory, published string) error {
	if !parent.unchanged() || !holder.unchanged() || !staging.unchanged() {
		return errors.New("The newly created destination or the staging directory changed; nothing was published")
	}
	if err := requireBundlePathAbsent(published); err != nil {
		return err
	}
	if err := renameBundle(staging.path, published); err != nil {
		return fmt.Errorf("Could not publish the standalone copy: %w", err)
	}
	return nil
}

func requireBundlePathAbsent(path string) error {
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return errors.New("The publication path is occupied or could not be confirmed to be unused; nothing will be overwritten")
	}
	return nil
}

func bundleSources(sources []string, parent, dst string) ([]bundleDirectory, error) {
	origins := make([]bundleDirectory, 0, len(sources))
	for _, source := range sources {
		origin, err := bundleDirectoryAt(source)
		if err != nil {
			return nil, fmt.Errorf("Sources must be explicit, existing ordinary local directories: %w", err)
		}
		for _, earlier := range origins {
			if os.SameFile(origin.info, earlier.info) {
				return nil, errors.New("Do not specify the same source directory more than once")
			}
		}
		relative, err := filepath.Rel(origin.path, dst)
		if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return nil, errors.New("The destination cannot be inside a source directory")
		}
		origins = append(origins, origin)
	}
	for path := parent; ; path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		for _, origin := range origins {
			if os.SameFile(info, origin.info) {
				return nil, errors.New("The destination cannot be inside a source directory")
			}
		}
		if filepath.Dir(path) == path {
			break
		}
	}
	return origins, nil
}

type bundleDirectory struct {
	path string
	info os.FileInfo
}

func bundleDirectoryAt(dir string) (bundleDirectory, error) {
	path, err := cleanBundlePath(dir)
	if err != nil {
		return bundleDirectory{}, err
	}
	if err := timeline.CheckPortableDirectory(path); err != nil {
		return bundleDirectory{}, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return bundleDirectory{}, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !bundlePhysicalSpelling(path) {
		return bundleDirectory{}, errors.New("The directory is a link, reparse point, or other alias")
	}
	return bundleDirectory{path, info}, nil
}

func (d bundleDirectory) unchanged() bool {
	current, err := bundleDirectoryAt(d.path)
	return err == nil && os.SameFile(d.info, current.info)
}

func cleanBundlePath(path string) (string, error) {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == "." || part == ".." {
			return "", errors.New("The carry-out path cannot contain . or .. segments")
		}
	}
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return "", errors.New("The carry-out path must be an absolute local path")
	}
	return clean, nil
}
