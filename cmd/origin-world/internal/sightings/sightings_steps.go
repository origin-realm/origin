package sightings

import (
	"context"
	"slices"

	"github.com/origin-realm/origin/cmd/origin-world/internal/nativeio"
	"github.com/origin-realm/origin/cmd/origin-world/packs/winter"
)

type WinterSightingSteps struct {
	CollectionSHA256 string              `json:"approved_sha256"`
	History          string              `json:"history"`
	From             int                 `json:"from"`
	To               int                 `json:"to"`
	Frames           []SightingStepFrame `json:"frames"`
}

type SightingStepFrame struct {
	winter.SightingFrame
	PrefixDigest string `json:"prefix_digest"`
}

// ReadWinterSightingSteps projects one first history from an already approved
// whole collection. It never reads the original history or authorizes a
// narrower recipient to hold this collection.
func ReadWinterSightingSteps(ctx context.Context, directory, approved, history string, from, to int) (WinterSightingSteps, error) {
	if !nativeio.ValidName(history) || from < 1 || to > winter.Steps || from > to {
		return WinterSightingSteps{}, invalidSightings("--steps-of must explicitly select an original history; the physical closed interval must be within 1..60")
	}
	if err := ctx.Err(); err != nil {
		return WinterSightingSteps{}, err
	}
	collection, err := readApprovedSightingCollection(directory, approved)
	if err != nil {
		return WinterSightingSteps{}, err
	}
	index := slices.IndexFunc(collection.Sources, func(source frozenSightingSource) bool { return source.History == history })
	if index < 0 {
		return WinterSightingSteps{}, invalidSightings("Not the explicitly selected first history of this approved collection; the verification parent does not also count as the first history")
	}
	source := collection.Sources[index]
	if to > source.Through {
		return WinterSightingSteps{}, invalidSightings("This first history has no recorded step reaching the physical step specified by --to")
	}
	result := WinterSightingSteps{
		CollectionSHA256: approved, History: history, From: from, To: to,
		Frames: make([]SightingStepFrame, 0, to-from+2),
	}
	for at := from - 1; at <= to; at++ {
		frame := source.Frames[at]
		if at == from-1 {
			frame.StepLoss = nil // Standing before the first requested step is context only.
		}
		if at == to {
			frame.Map = nil // This map predicts the unrequested step to+1.
		}
		result.Frames = append(result.Frames, SightingStepFrame{frame, source.Proofs[at].PrefixDigest})
	}
	return result, ctx.Err()
}
