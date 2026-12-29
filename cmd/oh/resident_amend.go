package main

import (
	"context"
	"errors"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh/resident"
)

// Only the explicit question flags construct an amendment or re-review.
func (cmd command) residentAmendQuestion(ctx context.Context, o residentOptions, amend, reconsider, basis, disposition string) error {
	if !cmd.materialOnly {
		return errors.New("Amendments and reconsiderations require an ordinary materials task selected with --ledger <volume> --material")
	}
	// The top-level parser already rejects --material plus an explicit --at.
	// command.at otherwise carries the Git default HEAD even in materials mode.
	if len(o.needs) != 0 || len(o.scope) != 0 || o.contract != "" || o.native != "" {
		return errors.New("Amendments and reconsiderations bind the exact prior ticket in this volume. Do not combine with --needs, --scope, --contract, --native, or --at")
	}
	if strings.TrimSpace(o.words) == "" {
		return errors.New("Use --words to describe the specific request for amendment or reconsideration")
	}
	req := resident.AmendmentRequest{ID: o.id, Target: amend, Words: o.words}
	switch {
	case amend != "":
		if reconsider != "" || basis != "" || disposition != "" {
			return errors.New("--amend must not be combined with --re-review, --basis, or --disposition")
		}
		if o.original != "" {
			original, err := readResidentFlagInput(o.original, "--original takes the path to a readable UTF-8 amendment request file, not the text itself")
			if err != nil {
				return err
			}
			req.Original = original
		}
	case reconsider != "":
		if strings.TrimSpace(basis) == "" || o.original != "" {
			return errors.New("Reconsideration requires an adopted --basis. The program binds the original, so --original is not accepted")
		}
		req.Target, req.Basis = reconsider, basis
		switch disposition {
		case "change":
			req.Intent = resident.AmendmentChange
		case "keep":
			req.Intent = resident.AmendmentKeep
		default:
			return errors.New("Specify either --disposition change or --disposition keep for reconsideration")
		}
	default:
		return errors.New("Specify --amend <adopted-prior-task>, or --re-review <affected-prior-task> --basis <adopted-amendment-task> --disposition change|keep")
	}

	s, _, err := cmd.stageScoped(ctx, true, true, "")
	if err != nil {
		return err
	}
	s, err = resident.FileAmendment(ctx, cmd.dir, s, req)
	if err != nil {
		return err
	}
	return cmd.writeRecord(s, s.Log[len(s.Log)-1])
}
