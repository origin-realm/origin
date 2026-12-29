package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

func (cmd command) nativeReview(ctx context.Context, archive resident.Archive, s oh.Snapshot, row oh.Row, entry oh.Entry) error {
	review := entry.Verification
	check, err := cmd.calculateNativeReview(ctx, archive, s, row)
	if err != nil {
		return err
	}
	result := check.output
	exit := 0
	if check.unproved != nil {
		if review.Approved {
			return fmt.Errorf("Native verification did not establish the result. You may explicitly use --reject, but you cannot record approval: %w", check.unproved)
		}
		exit = 1
		result = []byte(resident.NativeUnproved)
	} else {
		review.Proof = &oh.ReplayProof{Input: check.input, Result: oh.BytesDigest(result)}
	}
	ref, err := archive.Put(ctx, result)
	if err != nil {
		return err
	}
	receipt := oh.NewMaterialReceipt(row.Submission.CheckInput, row.Question.Check, exit, ref)
	review.After = &receipt
	if _, err := cmd.append(ctx, s, entry); err != nil {
		return err
	}
	if !review.Approved {
		cmd.writeReceipt.set(materialWriteCommittedRejected)
		if check.unproved == nil {
			return errors.New("Verification passed, but the human reviewer rejected it; dissent recorded")
		}
		return errors.New("Recorded a non-passing verdict for the native task. It can be claimed again; this verdict is not a disproof")
	}
	return nil
}
