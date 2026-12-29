package sightings

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/cmd/origin-world/internal/nativeio"
	"github.com/origin-realm/origin/cmd/origin-world/packs/winter"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const (
	SightingsCollectionFile    = "winter-sightings-collection.json"
	sightingsCollectionVersion = 1
	sightingsCollectionLimit   = 64 << 20
)

type sightingCollection struct {
	Version int                    `json:"version"`
	World   string                 `json:"world"`
	Rule    string                 `json:"rule"`
	Sources []frozenSightingSource `json:"sources"`
}

type frozenSightingSource struct {
	SightingSource
	Frames []winter.SightingFrame `json:"frames"`
	Proofs []SightingProof        `json:"proofs"`
}

type SealedWinterSightings struct {
	Directory string           `json:"directory"`
	File      string           `json:"file"`
	SHA256    string           `json:"sha256"`
	Rule      string           `json:"rule"`
	Sources   []SightingSource `json:"sources"`
}

// SealWinterSightings freezes public guide frames of explicitly selected
// histories before any downstream question. Only the separate receipt is to
// be used for conveying whose whole collection was approved.
func SealWinterSightings(ctx context.Context, engine entry.Engine, selected [][]string, destination string) (SealedWinterSightings, error) {
	root := filepath.FromSlash(engine.Root)
	destination = filepath.FromSlash(destination)
	if !filepath.IsAbs(destination) || destination != filepath.Clean(destination) || !filepath.IsLocal(filepath.Base(destination)) {
		return SealedWinterSightings{}, invalidSightings("--seal must name a new absolute local directory under an existing ordinary parent directory")
	}
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		return SealedWinterSightings{}, invalidSightings("--seal destination already exists or its absence cannot be confirmed; will not overwrite")
	}
	parent, err := sightingSealParent(filepath.Dir(destination), root)
	if err != nil {
		return SealedWinterSightings{}, err
	}
	collection, err := captureSightingCollection(ctx, engine, selected)
	if err != nil {
		return SealedWinterSightings{}, err
	}
	if err := collection.validate(); err != nil {
		return SealedWinterSightings{}, err
	}
	raw, err := encodeSightingCollection(collection)
	if err != nil {
		return SealedWinterSightings{}, err
	}
	if len(raw) > sightingsCollectionLimit {
		return SealedWinterSightings{}, invalidSightings("Collection exceeds the accepted size; nothing was written")
	}
	if err := ctx.Err(); err != nil {
		return SealedWinterSightings{}, err
	}
	if current, err := sightingSealParent(filepath.Dir(destination), root); err != nil || !os.SameFile(parent, current) {
		return SealedWinterSightings{}, invalidSightings("--seal parent directory changed; nothing was written")
	}
	if err := os.Mkdir(destination, 0700); err != nil {
		return SealedWinterSightings{}, invalidSightings("Cannot exclusively create the new collection directory; will not overwrite")
	}
	if err := timeline.CheckPortableDirectory(destination); err != nil {
		return SealedWinterSightings{}, invalidSightings("Cannot verify the new collection directory")
	}
	if err := nativeio.WriteNewFile(filepath.Join(destination, SightingsCollectionFile), raw); err != nil {
		return SealedWinterSightings{}, invalidSightings("Collection write incomplete; no digest issued")
	}
	sha := sightingCollectionDigest(raw)
	if _, err := readApprovedSightingCollection(destination, sha); err != nil {
		return SealedWinterSightings{}, invalidSightings("Collection failed post-write verification; no digest issued")
	}
	receipt := SealedWinterSightings{Directory: destination, File: SightingsCollectionFile, SHA256: sha, Rule: collection.Rule}
	for _, source := range collection.Sources {
		receipt.Sources = append(receipt.Sources, source.SightingSource)
	}
	return receipt, ctx.Err()
}

func sightingSealParent(parent, root string) (os.FileInfo, error) {
	if timeline.CheckPortableDirectory(parent) != nil {
		return nil, invalidSightings("--seal parent must be an existing, non-linked directory")
	}
	if timeline.CheckPortableDirectory(root) != nil {
		return nil, invalidSightings("--public-root must point to an existing, non-linked absolute local history library")
	}
	source, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	result, err := os.Lstat(parent)
	if err != nil {
		return nil, err
	}
	for path := parent; ; path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if os.SameFile(info, source) {
			return nil, invalidSightings("--seal destination must not be inside the original history library")
		}
		if path == filepath.Dir(path) {
			return result, nil
		}
	}
}

// QueryWinterSightingsCollection requires independent approval of the exact
// frozen bytes. It never opens a source history or loads a weather table.
// With a cell, it explains the whole winter, not just matching intervals.
func QueryWinterSightingsCollection(ctx context.Context, directory, approved string, query winter.SightingQuery, witnesses bool, cell *winter.SightingCell) (WinterSightingsReport, error) {
	if err := validateSightingCell(cell); err != nil {
		return WinterSightingsReport{}, err
	}
	if err := query.Validate(); err != nil {
		return WinterSightingsReport{}, invalidSightings(err.Error())
	}
	if err := ctx.Err(); err != nil {
		return WinterSightingsReport{}, err
	}
	collection, err := readApprovedSightingCollection(directory, approved)
	if err != nil {
		return WinterSightingsReport{}, err
	}
	return querySightingCollection(ctx, collection, cell, WinterSightingsReport{
		CollectionSHA256: approved, Query: query, WitnessesIncluded: witnesses,
	})
}

func readApprovedSightingCollection(directory, approved string) (sightingCollection, error) {
	var collection sightingCollection
	if !nativeio.ValidNativeRoot(approved) {
		return collection, invalidSightings("Collection requires --approved-sha256 sha256:<64 lowercase hexadecimal characters>, obtained separately from outside the carrier")
	}
	file, err := timeline.OpenPortableFile(filepath.FromSlash(directory), SightingsCollectionFile)
	if err != nil {
		return collection, invalidSightings("Could not find the fixed collection file in the explicitly selected, non-linked directory " + SightingsCollectionFile)
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, sightingsCollectionLimit+1))
	if err != nil || len(raw) > sightingsCollectionLimit || sightingCollectionDigest(raw) != approved ||
		timeline.RecheckPortableFile(file) != nil {
		return collection, invalidSightings("Collection does not match the externally approved fixed bytes; collection not inspected")
	}
	// No projection data is used before checking both the external approval
	// and the exact encoding of a fully typed, path-free collection.
	if nativeio.DecodeStrict(raw, &collection) != nil {
		return collection, invalidSightings("Not a recognized winter observations collection")
	}
	canonical, err := encodeSightingCollection(collection)
	if err != nil || !bytes.Equal(raw, canonical) {
		return collection, invalidSightings("Not a canonical winter observations collection encoding")
	}
	if err := collection.validate(); err != nil {
		return collection, err
	}
	return collection, nil
}

func encodeSightingCollection(collection sightingCollection) ([]byte, error) {
	data, err := json.Marshal(collection)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func sightingCollectionDigest(raw []byte) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
}

func (collection sightingCollection) validate() error {
	if collection.Version != sightingsCollectionVersion || collection.World != winter.ID ||
		winter.RecognizeSightingRule(collection.Rule) == nil || len(collection.Sources) == 0 {
		return invalidSightings("Collection version, rules, or original history list do not match")
	}
	var previous string
	for _, source := range collection.Sources {
		if source.History <= previous || !validSightingCut(source.SightingCut) ||
			source.Through+1 != len(source.Frames) || len(source.Frames) != len(source.Proofs) {
			return invalidSightings("Collection first history, cut, or frame certificate does not match")
		}
		previous = source.History
		if err := winter.ValidateSightingFrames(source.Frames); err != nil {
			return invalidSightings(err.Error())
		}
		seen := map[string]bool{source.History: true}
		through := source.Through
		for _, ancestor := range source.Ancestors {
			if !validSightingCut(ancestor) || ancestor.Through > through || seen[ancestor.History] {
				return invalidSightings("Identity or cut of a collection verification parent does not match")
			}
			seen[ancestor.History] = true
			through = ancestor.Through
		}
		for at, proof := range source.Proofs {
			origin := source.SightingCut
			for i := len(source.Ancestors) - 1; i >= 0; i-- {
				if cut := source.Ancestors[i]; at <= cut.Through {
					origin = cut
					break
				}
			}
			if proof.History != origin.History || !nativeio.ValidNativeRoot(proof.PrefixDigest) ||
				(at == origin.Through && proof.PrefixDigest != origin.Digest) {
				return invalidSightings("Collection per-step history or parent fingerprint does not match")
			}
		}
	}
	return nil
}

func validSightingCut(cut SightingCut) bool {
	return nativeio.ValidName(cut.History) && cut.Through >= 0 && cut.Through <= winter.Steps && nativeio.ValidNativeRoot(cut.Digest)
}
