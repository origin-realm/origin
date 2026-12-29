package installgen

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// VerifyCandidate checks a reviewed registry candidate against the current
// pack layout and builds ./packs with that candidate in place of installed.go.
func VerifyCandidate(root, candidate string) error {
	return verifyCandidate(root, candidate, buildCandidate)
}

func verifyCandidate(root, candidate string, build func(root, checkout string, source []byte) error) error {
	root, checkout, err := packRoot(root)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(candidate) || !filepath.IsLocal(filepath.Base(candidate)) || !strings.HasSuffix(candidate, ".go") {
		return errors.New("select an absolute .go candidate path")
	}
	candidate = filepath.Clean(candidate)
	before, err := readCandidateState(root, checkout, candidate)
	if err != nil {
		return err
	}
	if !registryMatches(before.candidate.contents, before.rendered) {
		return fmt.Errorf("%s: candidate does not match the current pack registry", candidate)
	}

	buildErr := build(root, checkout, before.candidate.contents)
	after, err := readCandidateState(root, checkout, candidate)
	if err != nil {
		return errors.Join(buildErr, fmt.Errorf("could not recheck the registry after building: %w", err))
	}
	if !before.candidate.unchanged(after.candidate) {
		return errors.Join(buildErr, fmt.Errorf("%s: candidate changed during verification", candidate))
	}
	if !before.installed.unchanged(after.installed) {
		return errors.Join(buildErr, fmt.Errorf("%s: active registry changed during verification", filepath.Join(root, registry)))
	}
	if !before.sameLayout(after) || !registryMatches(after.candidate.contents, after.rendered) {
		return errors.Join(buildErr, errors.New("pack directory layout or registration markers changed during verification"))
	}
	return buildErr
}

type fileVersion struct {
	info     os.FileInfo
	contents []byte
}

func readVersion(path string) (fileVersion, error) {
	file, err := openRegular(path)
	if err != nil {
		return fileVersion{}, err
	}
	defer file.Close()
	contents, err := io.ReadAll(file)
	if err != nil {
		return fileVersion{}, err
	}
	info, err := file.Stat()
	return fileVersion{info: info, contents: contents}, err
}

func (before fileVersion) unchanged(after fileVersion) bool {
	return os.SameFile(before.info, after.info) &&
		before.info.ModTime().Equal(after.info.ModTime()) &&
		bytes.Equal(before.contents, after.contents)
}

type packVersion struct {
	name    string
	info    os.FileInfo
	markers []bool
}

type candidateState struct {
	candidate, installed fileVersion
	root                 os.FileInfo
	packs                []packVersion
	rendered             []byte
}

func readCandidateState(root, checkout, candidate string) (candidateState, error) {
	if err := requireExternalDirectory(checkout, filepath.Dir(candidate)); err != nil {
		return candidateState{}, err
	}
	if err := requirePlainDirectory(root); err != nil {
		return candidateState{}, err
	}
	var state candidateState
	var err error
	state.root, err = os.Lstat(root)
	if err != nil {
		return candidateState{}, err
	}
	state.candidate, err = readVersion(candidate)
	if err != nil {
		return candidateState{}, err
	}
	state.installed, err = readVersion(filepath.Join(root, registry))
	if err != nil {
		return candidateState{}, err
	}
	if os.SameFile(state.candidate.info, state.installed.info) {
		return candidateState{}, errors.New("the candidate must not be another name for the active registry")
	}
	dirs, rendered, err := render(root)
	if err != nil {
		return candidateState{}, err
	}
	state.rendered = rendered
	for _, name := range dirs {
		dir := filepath.Join(root, name)
		info, err := os.Lstat(dir)
		if err != nil {
			return candidateState{}, err
		}
		pack := packVersion{name: name, info: info}
		for _, kind := range specialRegistrations {
			marked, err := hasProgramMarker(filepath.Join(dir, kind.file), kind.marker)
			if err != nil {
				return candidateState{}, err
			}
			pack.markers = append(pack.markers, marked)
		}
		state.packs = append(state.packs, pack)
	}
	return state, nil
}

func (before candidateState) sameLayout(after candidateState) bool {
	return os.SameFile(before.root, after.root) &&
		slices.EqualFunc(before.packs, after.packs, func(a, b packVersion) bool {
			return a.name == b.name && os.SameFile(a.info, b.info) && slices.Equal(a.markers, b.markers)
		})
}

// Cache directories may not have been created yet. Inspect each existing
// ancestor, including its identity so alternate checkout names are rejected.
func requireExternalDirectory(checkout, path string) error {
	if !filepath.IsAbs(path) || strings.HasPrefix(filepath.VolumeName(path), "\\\\") {
		return fmt.Errorf("%s: expected an absolute local directory outside the source checkout", path)
	}
	checkoutInfo, err := os.Stat(checkout)
	if err != nil {
		return err
	}
	for dir := filepath.Clean(path); ; dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if err == nil {
			if !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
				return fmt.Errorf("%s: expected an ordinary directory, not a link", dir)
			}
			if os.SameFile(info, checkoutInfo) {
				return fmt.Errorf("%s: directory must be outside the source checkout", path)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if filepath.Dir(dir) == dir {
			return nil
		}
	}
}
