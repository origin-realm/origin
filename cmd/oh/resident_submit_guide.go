package main

import (
	"context"
	"slices"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

type residentSubmitGuide struct {
	Command      string                     `json:"command,omitempty"`
	Instructions string                     `json:"instructions"`
	BasisNotices []residentClaimBasisNotice `json:"basisNotices,omitempty"`
}

func (cmd command) residentSubmitGuide(ctx context.Context, archive resident.Archive, s oh.Snapshot, detail resident.Detail, includeCommand bool) *residentSubmitGuide {
	row := detail.Task
	q := row.Question
	if !cmd.materialOnly || q.Material == "" || !resident.IsQuestion(q) || q.MaterialChecker != "" ||
		row.Claim == nil || row.ClaimRef == "" || detail.Packet == nil || row.Status == oh.Pending || row.Status == oh.Passed {
		return nil
	}
	upstream, err := cmd.residentUpstream(ctx, archive, s, row)
	if err != nil || !slices.Equal(upstream, detail.Packet.Upstream) {
		return nil
	}
	const meaning = "Use the current claimRef for --claim, not claim.packet. Set --body to the path of a body file outside the volume, not the body text. The submit command neither needs nor accepts --model. "
	guide := &residentSubmitGuide{Instructions: meaning + "The current holder can use resident handoff --by with their own seat and family to see the submit command. This view is read-only and does not sign on anyone's behalf."}
	if includeCommand {
		base := cmd.residentLedgerCommand() + " resident"
		guide.Command = base + " submit" +
			residentPickShellFlag("--id", row.Task) + residentPickShellFlag("--by", row.Claim.By.Name) +
			residentPickShellFlag("--family", row.Claim.By.Family) + residentPickShellFlag("--claim", string(row.ClaimRef)) +
			" --body " + residentPromptPath("Enter the absolute path to the body file outside the volume")
		guide.Instructions = meaning + "Only the current holder may use this command. Late or invalid claim tickets are not accepted."
		if strings.TrimSpace(row.Claim.Model) != "" && cmd.residentEvidenceEligible(s, detail) {
			guide.Instructions += " Optionally add --evidence 'label=<local-absolute-file-path>' to the submit command. Repeat the flag with a different short ASCII label for each attachment. Limits: 16 files, 256 KiB of raw attachment bytes in total, and 2 MiB for the response including its appendix. " +
				"The raw attachment bytes are visible with the body to readers of the entire volume. Attach only files authorized for that audience; do not attach private material or credentials. " +
				"After submission, locate the supporting evidence with " + residentPickReadCommand(base, "handoff", row.Task) +
				", then use takeEvidenceCommand to extract it for that ticket. Match labels against evidence.json and do not execute the attachments."
		}
	}
	if notices, err := archive.ClaimBasisNotices(ctx, s, detail); err == nil {
		for _, notice := range notices {
			guide.BasisNotices = append(guide.BasisNotices, cmd.formatResidentClaimBasisNotice(notice))
		}
	}
	return guide
}
