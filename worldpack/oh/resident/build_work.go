package resident

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident/countercheck"
)

// WriteClaimPacket preserves the shared wire format; it does not issue a claim.
func (a Archive) WriteClaimPacket(ctx context.Context, d Detail, upstream []oh.Use, commit, tree string) (oh.Ref, *Packet, error) {
	packet := &Packet{Task: d.Task.Task, Question: d.QuestionRef, Original: d.OriginalRef,
		PriorSubmission: d.Task.Ticket, PriorReceipt: d.ReceiptID(), Upstream: upstream,
		Commit: commit, Tree: tree}
	put := a.PutJSON
	if ordinaryMaterialQuestion(d.Task.Question) {
		put = a.putWorkMetadata
	}
	ref, err := put(ctx, *packet)
	if err != nil {
		return "", nil, err
	}
	return ref, packet, nil
}

// WriteSubmissionMaterials preserves the ordinary and native manifest formats.
// Its caller must validate the live claim and decide whether to append a ticket.
func (a Archive) WriteSubmissionMaterials(ctx context.Context, d Detail, upstream []oh.Use, body []byte) (input, bodyRef oh.Ref, err error) {
	if d.Task.Claim == nil {
		return "", "", errors.New("Use the current claim packet to submit")
	}
	checker := d.Task.Question.MaterialChecker
	if countercheck.IsSegment(checker) || checker == countercheck.PackedHalts {
		if err := CheckNativeBody(d.Task.Question, []byte(d.Original), body); err != nil {
			return "", "", err
		}
	}
	if checker == countercheck.PackedHalts {
		if _, err := UnpackCertificate(body); err != nil {
			return "", "", err
		}
	}
	bodyRef, err = a.Put(ctx, body)
	if err != nil {
		return "", "", err
	}
	if d.Task.Question.MaterialChecker != "" {
		input, err = a.writeNativeManifest(ctx, d, body, upstream)
	} else {
		manifest := Submission{Original: d.OriginalRef, Body: bodyRef, Upstream: upstream}
		if d.Task.Question.Material == "" {
			manifest.Packet = d.Task.Claim.Packet
		}
		if ordinaryMaterialQuestion(d.Task.Question) {
			input, err = a.putWorkMetadata(ctx, manifest)
		} else {
			input, err = a.PutJSON(ctx, manifest)
		}
	}
	return input, bodyRef, err
}

func (a Archive) writeNativeManifest(ctx context.Context, d Detail, body []byte, upstream []oh.Use) (oh.Ref, error) {
	original := []byte(d.Original)
	if err := CheckNativeBody(d.Task.Question, original, body); err != nil {
		return "", err
	}
	manifest := oh.MaterialManifest{Original: original, Body: body, Packet: d.Task.Claim.Packet}
	for _, dep := range upstream {
		if dep.CheckInput == "" {
			return "", fmt.Errorf("Native prerequisite %s has no material manifest", dep.Task)
		}
		raw, err := a.Raw(ctx, dep.CheckInput)
		if err != nil {
			return "", err
		}
		manifest.Upstream = append(manifest.Upstream, oh.MaterialUse{
			Task: dep.Task, Submission: dep.Submission, Manifest: raw,
		})
	}
	wire, err := json.Marshal(manifest)
	if err != nil {
		return "", err
	}
	if len(wire) > oh.MaxMaterialManifestBytes {
		return "", fmt.Errorf("Native manifest exceeds %d bytes; nothing was submitted", oh.MaxMaterialManifestBytes)
	}
	return a.Put(ctx, wire)
}

// WriteExternalReceipt stores a report without approving it. Ordinary
// material uses the same task-ID check as its packet and manifest.
func (a Archive) WriteExternalReceipt(ctx context.Context, d Detail, receipt Receipt) (oh.Ref, error) {
	row := d.Task
	if !ordinaryMaterialQuestion(row.Question) {
		return a.PutJSON(ctx, receipt)
	}
	if row.Status != oh.Pending || row.Submission == nil || receipt.Task != row.Task || receipt.Submission != row.Ticket ||
		receipt.Input != row.Submission.CheckInput {
		return "", errors.New("The external verdict is not bound to the current material question and submission ticket")
	}
	return a.putWorkMetadata(ctx, receipt)
}

func ordinaryMaterialQuestion(q oh.Question) bool {
	return q.Material != "" && q.MaterialChecker == "" && IsQuestion(q)
}

// CurrentUpstream derives the binding from current admitted tickets, never
// from caller-provided material or an obsolete packet.
func (a Archive) CurrentUpstream(ctx context.Context, s oh.Snapshot, row oh.Row) ([]oh.Use, error) {
	var upstream []oh.Use
	for _, id := range row.Question.Needs {
		if inherited, ok := inheritedRow(s, id); ok {
			proof, err := readInheritedProof(ctx, s, inherited)
			if err != nil {
				return nil, err
			}
			upstream = append(upstream, proof.use)
			continue
		}
		dep, ok := s.RowAt(len(s.Log), id)
		if !ok || dep.Status != oh.Passed {
			return nil, fmt.Errorf("Prerequisite %s has not passed", id)
		}
		if IsQuestion(dep.Question) {
			if _, err := a.Detail(ctx, s, dep); err != nil {
				return nil, fmt.Errorf("Prerequisite %s: %w", id, err)
			}
		}
		use := oh.Use{Task: id, Submission: dep.Ticket, Tree: dep.Submission.Tree}
		if dep.Question.Material != "" {
			use.CheckInput = dep.Submission.CheckInput
		}
		upstream = append(upstream, use)
	}
	return upstream, nil
}
