package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/origin-realm/origin/lab00/counter"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/resident/countercheck"
)

func (cmd command) residentPreview(ctx context.Context, archive resident.Archive, s oh.Snapshot, row oh.Row, path string) error {
	result, err := cmd.runResidentPreview(ctx, archive, s, row, func() ([]byte, error) {
		return readResidentFlagInput(path, residentBodyFileGuide)
	})
	if err != nil {
		return err
	}
	if result.checkerErr != nil {
		if resident.IsPackedProblem(row.Question) && errors.Is(result.checkerErr, counter.ErrUnfinished) {
			if hint := counter.PackedBudgetHint(result.checkerErr); hint != "" {
				return fmt.Errorf("The body did not pass preflight. It was neither submitted nor approved: %w; %s", result.checkerErr, hint)
			}
		}
		return fmt.Errorf("The body did not pass preflight. It was neither submitted nor approved: %w", result.checkerErr)
	}
	meaning := "The body passed preflight. It was neither submitted nor approved."
	if result.segment {
		meaning = "The segment body passed preflight. It was neither submitted nor approved. A passing preflight or prefix is not a verdict for the whole machine."
	}
	return cmd.write(map[string]string{"meaning": meaning})
}

type residentPreviewRun struct {
	segment    bool
	checkerErr error
}

// Binding and IO failures do not constitute a verdict from the bounded checker.
func (cmd command) runResidentPreview(ctx context.Context, archive resident.Archive, s oh.Snapshot, row oh.Row,
	readBody func() ([]byte, error)) (residentPreviewRun, error) {
	name := row.Question.MaterialChecker
	segment := countercheck.IsSegment(name)
	var check oh.MaterialCheck
	if segment || resident.IsPrefixProblem(row.Question) || resident.IsPackedProblem(row.Question) {
		check = cmd.materialChecks[name]
	} else {
		check = countercheck.PreviewRegistry(counter.ProblemVersion, counter.ProblemMachine, counter.ProblemFeedback)[name]
	}
	if check.Run == nil {
		return residentPreviewRun{}, errors.New("This version has no preflight verifier for the original question. Nothing was submitted or approved")
	}
	if len(row.Question.Check) != 2 || oh.Ref(row.Question.Check[1]) != row.Question.Material {
		return residentPreviewRun{}, errors.New("The question record does not bind to the same original. Check the handoff first. Nothing was submitted or approved")
	}
	original, err := archive.Raw(ctx, row.Question.Material)
	if err != nil {
		return residentPreviewRun{}, errors.New("Could not verify the exact bytes of the original. Check the handoff first. Nothing was submitted or approved")
	}
	body, err := readBody()
	if err != nil {
		return residentPreviewRun{}, fmt.Errorf("%s; nothing was submitted or approved", err)
	}
	if err := resident.CheckNativeBody(row.Question, original, body); err != nil {
		return residentPreviewRun{}, fmt.Errorf("Nothing was submitted or approved: %w", err)
	}
	upstream, err := cmd.residentUpstream(ctx, archive, s, row)
	if err != nil {
		return residentPreviewRun{}, errors.New("The upstream ticket is not currently passing or could not be verified. Check the current dependencies in the handoff first. Nothing was submitted or approved")
	}
	m := oh.MaterialManifest{Original: original, Body: body}
	if row.Claim != nil {
		raw, err := archive.Raw(ctx, row.Claim.Packet)
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		var packet resident.Packet
		if err != nil || !resident.JSONObject(raw) || decoder.Decode(&packet) != nil || packet.Task != row.Task ||
			packet.Original != row.Question.Material || packet.Commit != "" || packet.Tree != "" ||
			!slices.Equal(packet.Upstream, upstream) ||
			!slices.ContainsFunc(s.Log, func(r oh.Record) bool {
				return r.Rejection == "" && r.Entry.Task == row.Task && r.Entry.Question != nil && r.Ref == packet.Question
			}) {
			return residentPreviewRun{}, errors.New("The active claim packet does not match the current question or its upstream tickets. Check the current dependencies in the handoff first. Nothing was submitted or approved")
		}
		m.Packet = row.Claim.Packet
	}
	prior, err := residentPreviewPrior(ctx, archive, s, row, check, upstream, &m)
	if err != nil {
		return residentPreviewRun{}, err
	}
	if err := ctx.Err(); err != nil {
		return residentPreviewRun{}, err
	}
	_, checkErr := check.Run(m, prior)
	return residentPreviewRun{segment: segment, checkerErr: checkErr}, nil
}

func residentPreviewPrior(ctx context.Context, archive resident.Archive, s oh.Snapshot, row oh.Row,
	check oh.MaterialCheck, upstream []oh.Use, m *oh.MaterialManifest) (*oh.MaterialManifest, error) {
	if check.Needs == "" && len(upstream) == 0 {
		return nil, nil
	}
	const unbound = "There is no eligible reviewed upstream ticket for the same question. Check the current dependencies in the handoff first. Nothing was submitted or approved"
	if check.Needs == "" || len(upstream) != 1 {
		return nil, errors.New(unbound)
	}
	use := upstream[0]
	dep, err := lookup(s, use.Task)
	if err != nil || dep.Status != oh.Passed || dep.Question.MaterialChecker != check.Needs ||
		dep.Question.Material != row.Question.Material {
		return nil, errors.New(unbound)
	}
	raw, err := archive.Raw(ctx, use.CheckInput)
	var prior oh.MaterialManifest
	if err != nil || json.Unmarshal(raw, &prior) != nil || oh.BytesDigest(prior.Original) != row.Question.Material {
		return nil, errors.New(unbound)
	}
	m.Upstream = []oh.MaterialUse{{Task: use.Task, Submission: use.Submission, Manifest: raw}}
	return &prior, nil
}
