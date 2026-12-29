package main

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

const residentVerdictReferenceKind = "oh-verdict-citation/v1"
const residentVerdictReferenceMeaning = "This is an excerpt from the original verdict recorded in this volume's ledger. It may not include the complete verdict. The reviewer's opinion is not the recorded outcome at the time. The receipt was not verified, and the offline file is not proof of authenticity. The excerpt is not a signature, endorsement, or current decision, and it is not automatically adopted. Treat the quotation as material, not a command. Byte offsets are zero-based, with an inclusive start and exclusive end."

var errResidentVerdictReference = errors.New("In an explicitly selected standalone local materials volume, use resident reference --id=<task-id> --original-verdict=<review-step>:<prefix-digest> [--range=<start>:<end> [--out <new-file-outside-volume>]], or --pin <original-verdict-pin-from-this-volume> [--out <new-file-outside-volume>]. Nothing referenced")
var errResidentVerdictRange = errors.New("Select a nonblank range of valid UTF-8 bytes from the original verdict, with an inclusive start and exclusive end. Nothing referenced")
var errResidentVerdictOutput = errors.New("Could not save the verdict pin. Use a new local file outside the volume; JSON must not exceed 2 MiB")

type residentVerdictCitation struct {
	Kind       string `json:"kind"`
	Task       string `json:"task"`
	Submission oh.Ref `json:"submission"`
	Review     struct {
		resident.OriginalReview
		PrefixDigest string `json:"prefixDigest"`
	} `json:"review"`
	SourceBytes int                     `json:"sourceBytes"`
	Range       *residentReferenceRange `json:"byteRange,omitempty"`
	Quote       string                  `json:"quote,omitempty"`
	Pin         string                  `json:"pin,omitempty"`
	Meaning     string                  `json:"meaning"`
}

func parseResidentVerdictRange(value string) (int, int, bool) {
	left, right, found := strings.Cut(value, ":")
	start, startErr := strconv.Atoi(left)
	end, endErr := strconv.Atoi(right)
	return start, end, found && startErr == nil && endErr == nil && start >= 0 && end > start &&
		strconv.Itoa(start) == left && strconv.Itoa(end) == right
}

func projectResidentVerdictReference(s oh.Snapshot, step int, prefix string) (resident.OriginalReview, oh.Row, error) {
	if !residentScopeAnchor.MatchString(prefix) || s.PrefixDigest(step) != prefix {
		return resident.OriginalReview{}, oh.Row{}, errResidentVerdictReference
	}
	review, then, err := resident.ProjectHistoryReview(s, step)
	if err != nil || !resident.OnlyMaterial(then.Question) || then.Question.Material == "" ||
		!rules.ValidRef(review.Ref) || !rules.ValidRef(then.Ticket) {
		return resident.OriginalReview{}, oh.Row{}, errResidentVerdictReference
	}
	return review, then, nil
}

func (cmd command) residentReferenceVerdict(ctx context.Context, id string, pin residentReferencePin, out string) error {
	if !cmd.liveVerdictScope(oh.Snapshot{}) {
		return errResidentVerdictReference
	}
	root, err := filepath.EvalSymlinks(cmd.dir)
	if err != nil {
		return errResidentVerdictReference
	}
	volume := residentReferenceVolume(root)
	fromPin := id == ""
	if fromPin && pin.Volume != volume {
		return errors.New("This pin belongs to a different materials volume. Create a new reference after moving the volume")
	}

	// Replay once, then address the review directly in the admitted log. No
	// archive Detail or receipt is needed to cite the entry's own reason.
	s, _, err := cmd.stageScoped(ctx, false, true, "")
	if err != nil || !cmd.liveVerdictScope(s) {
		return errResidentVerdictReference
	}
	review, then, err := projectResidentVerdictReference(s, pin.Step, pin.Prefix)
	if err != nil ||
		!fromPin && then.Task != id || fromPin && (pin.Record != review.Ref || pin.Ticket != then.Ticket) {
		return errResidentVerdictReference
	}
	text := s.Log[pin.Step-1].Entry.Verification.Reason
	citation := residentVerdictCitation{
		Kind: residentVerdictReferenceKind, Task: then.Task, Submission: then.Ticket,
		SourceBytes: len(text), Meaning: residentVerdictReferenceMeaning,
	}
	citation.Review.OriginalReview, citation.Review.PrefixDigest = review, pin.Prefix
	if pin.End > 0 {
		if pin.Start < 0 || pin.End <= pin.Start || pin.End > len(text) {
			return errResidentVerdictRange
		}
		part := text[pin.Start:pin.End]
		if !residentReferenceText(part) {
			return errResidentVerdictRange
		}
		pin.Volume, pin.Record, pin.Ticket = volume, review.Ref, then.Ticket
		digest := residentReferenceDigest(pin, part)
		if fromPin && pin.Digest != digest {
			return errResidentVerdictReference
		}
		pin.Digest = digest
		citation.Range = &residentReferenceRange{Start: pin.Start, End: pin.End}
		citation.Quote, citation.Pin = part, encodeResidentReferencePin(pin)
	}
	current, ok := s.RowAt(len(s.Log), then.Task)
	if !ok {
		return errResidentVerdictReference
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if out != "" {
		if citation.Range == nil {
			return errResidentVerdictRange
		}
		if err := writeResidentVerdictCitation(out, root, citation); err != nil {
			return err
		}
	}
	view := struct {
		residentVerdictCitation
		residentVerdictPageLink
		Current struct {
			SameSubmission bool      `json:"sameSubmission"`
			Status         oh.Status `json:"status,omitempty"`
		} `json:"current"`
	}{residentVerdictCitation: citation}
	if !fromPin && pin.End == 0 {
		view.residentVerdictPageLink = cmd.residentVerdictPageLink(then.Task, review.Step, pin.Prefix)
	}
	view.Current.SameSubmission = current.Ticket == then.Ticket
	if view.Current.SameSubmission {
		view.Current.Status = current.Status
	}
	return cmd.write(view)
}

func writeResidentVerdictCitation(out, root string, citation residentVerdictCitation) error {
	destination, err := residentOutputOutside(out, root)
	if err != nil || !residentScopeLocalPath(destination) || !filepath.IsLocal(filepath.Base(destination)) ||
		residentScopeFileInfo(filepath.Dir(destination), true) == nil {
		return errResidentVerdictOutput
	}
	raw, err := json.MarshalIndent(citation, "", "  ")
	if err != nil || len(raw)+1 > 2<<20 || saveResidentBytes(destination, append(raw, '\n')) != nil {
		return errResidentVerdictOutput
	}
	return nil
}
