package scaleprofile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"

	"github.com/origin-realm/origin/proto/spec"
)

const ProfilePath = "entities.warden.scale-profile"
const GridPath = "entities.samples.scale-grid"
const SummaryPath = "entities.samples.sample-count"
const ResultPath = "entities.warden.counter"

// Grid stores row-major unit markers. Positions are i*space_step and
// j*time_step, with both domains half-open at zero. No physical field model.
type Grid struct {
	ProfileID    spec.Hash `json:"profile_id"`
	SpaceSamples int64     `json:"space_samples"`
	TimeSamples  int64     `json:"time_samples"`
	Cells        []int64   `json:"cells"`
}

var hashText = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func ParseGrid(raw json.RawMessage) (Grid, error) {
	var g Grid
	var fields struct {
		ProfileID    spec.Hash       `json:"profile_id"`
		SpaceSamples int64           `json:"space_samples"`
		TimeSamples  int64           `json:"time_samples"`
		Cells        json.RawMessage `json:"cells"`
	}
	if err := strict(raw, &fields, MaxDetailBytes); err != nil {
		return g, err
	}
	if _, err := exactObject(raw, "profile_id", "space_samples", "time_samples", "cells"); err != nil {
		return g, err
	}
	g.ProfileID, g.SpaceSamples, g.TimeSamples = fields.ProfileID, fields.SpaceSamples, fields.TimeSamples
	if !hashText.MatchString(string(g.ProfileID)) || g.SpaceSamples <= 0 || g.TimeSamples <= 0 || g.SpaceSamples > MaxCells || g.TimeSamples > MaxCells || g.SpaceSamples > MaxCells/g.TimeSamples {
		return g, errors.New("invalid grid identity/shape")
	}
	// Shape/product checks precede the bounded cell allocation even when a
	// hostile direct reader input supplies many more cells than its metadata.
	d := json.NewDecoder(bytes.NewReader(fields.Cells))
	d.UseNumber()
	open, err := d.Token()
	if err != nil || open != json.Delim('[') {
		return g, errors.New("cells must be an array")
	}
	g.Cells = make([]int64, int(g.SpaceSamples*g.TimeSamples))
	index := 0
	for d.More() {
		if index >= len(g.Cells) {
			return Grid{}, errors.New("grid has extra cells")
		}
		token, err := d.Token()
		if err != nil {
			return Grid{}, err
		}
		if token != json.Number("1") {
			return Grid{}, errors.New("synthetic grid requires canonical unit markers")
		}
		g.Cells[index] = 1
		index++
	}
	if _, err := d.Token(); err != nil {
		return Grid{}, err
	}
	if index != len(g.Cells) {
		return Grid{}, errors.New("grid has missing cells")
	}
	return g, nil
}

func gridValue(g Grid) map[string]any {
	return map[string]any{"profile_id": string(g.ProfileID), "space_samples": g.SpaceSamples, "time_samples": g.TimeSamples, "cells": g.Cells}
}
func detailValue(g Grid) map[string]any {
	return map[string]any{GridPath: gridValue(g), SummaryPath: g.SpaceSamples * g.TimeSamples}
}

type prepared struct {
	profile Profile
	shape   shape
	id      spec.Hash
	bytes   int
}

func prepare(p Profile) (prepared, error) {
	var b prepared
	s, err := dimensions(p)
	if err != nil {
		return b, err
	}
	raw, err := wire(p)
	if err != nil {
		return b, err
	}
	id, err := spec.CanonicalDigest(raw)
	if err != nil {
		return b, err
	}
	// Empty cells are an encoding skeleton, never an admitted grid. Every
	// generated cell is the one-byte integer 1; N cells add N+(N-1) bytes.
	empty, err := spec.CanonicalBytes(detailValue(Grid{id, s.Space, s.Time, []int64{}}))
	if err != nil {
		return b, err
	}
	predicted := len(empty) + int(2*s.Count-1)
	if predicted > MaxDetailBytes || uint64(predicted) > p.ByteBudget {
		return b, errors.New("canonical generated-detail bytes exceed budget before allocation")
	}
	return prepared{p, s, id, predicted}, nil
}

// PredictDetailBytes performs bounded exact preflight without constructing cells.
func PredictDetailBytes(p Profile) (int, error) { b, err := prepare(p); return b.bytes, err }

func (b prepared) validateDetail(detail map[string]any) (Grid, error) {
	var zero Grid
	if len(detail) != 2 {
		return zero, errors.New("unexpected detail surface")
	}
	v, ok := detail[GridPath]
	if !ok {
		return zero, errors.New("missing canonical grid path")
	}
	raw, err := spec.CanonicalBytes(v)
	if err != nil {
		return zero, err
	}
	g, err := ParseGrid(raw)
	if err != nil {
		return zero, err
	}
	if g.ProfileID != b.id || g.SpaceSamples != b.shape.Space || g.TimeSamples != b.shape.Time {
		return zero, errors.New("detail disagrees with admitted profile")
	}
	summary, err := spec.CanonicalBytes(detail[SummaryPath])
	if err != nil || !bytes.Equal(summary, []byte(strconv.FormatInt(int64(len(g.Cells)), 10))) {
		return zero, errors.New("summary does not describe actual grid")
	}
	all, err := spec.CanonicalBytes(detail)
	if err != nil {
		return zero, err
	}
	if len(all) != b.bytes || uint64(len(all)) > b.profile.ByteBudget {
		return zero, fmt.Errorf("detail byte prediction mismatch: actual %d expected %d", len(all), b.bytes)
	}
	return g, nil
}
