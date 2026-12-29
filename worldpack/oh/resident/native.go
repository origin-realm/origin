package resident

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/worldpack/oh"
)

const (
	NativeBoundary        = "This question uses a registered native deterministic checker. A passing result requires consistent replay of the original manifest and approval from a different family. Failure, resource exhaustion, and rejection do not disprove the claim."
	SegmentPrefixBoundary = "Passing a segment prefix verifies only the prefix through this segment. It does not establish whether the entire machine halts."
	NativeUnproved        = `{"status":"native-unproved"}`
)

type NativeReview struct {
	Checker    string   `json:"checker"`
	ReceiptRef oh.Ref   `json:"receiptSha256"`
	OutputRef  oh.Ref   `json:"outputSha256"`
	Output     string   `json:"output"`
	Replayed   bool     `json:"replayed"`
	Approved   bool     `json:"reviewerApproved"`
	By         oh.Actor `json:"reviewer"`
	Reason     string   `json:"reason"`
}

func (a Archive) nativeSubmission(ctx context.Context, d Detail, record oh.Record, packet oh.Ref) (*Submission, string, error) {
	sub := record.Entry.Submission
	var native oh.MaterialManifest
	if err := a.decode(ctx, sub.CheckInput, &native); err != nil {
		return nil, "", err
	}
	problem := hasSeparateNativeBody(d.Task.Question)
	if native.Packet != packet || string(native.Original) != d.Original ||
		(!problem && !bytes.Equal(native.Body, native.Original)) ||
		sub.Scope != d.Task.Question.Material || len(native.Upstream) != len(record.Uses) ||
		len(record.Uses) != len(d.Packet.Upstream) {
		return nil, "", errors.New("The native submission's original, body, claim packet, or prerequisite bindings do not match")
	}
	if problem {
		if err := CheckNativeBody(d.Task.Question, native.Original, native.Body); err != nil {
			return nil, "", err
		}
	}
	for i, dep := range native.Upstream {
		use := record.Uses[i]
		if dep.Task != use.Task || dep.Submission != use.Submission || oh.BytesDigest(dep.Manifest) != use.CheckInput ||
			use != d.Packet.Upstream[i] {
			return nil, "", errors.New("The native submission does not bind the exact prerequisite material in the claim packet")
		}
	}
	material := &Submission{Original: d.OriginalRef, Body: oh.BytesDigest(native.Body), Packet: packet, Upstream: record.Uses}
	// The manifest suffices for ordinary replay. A custody copy must also
	// preserve the separately addressable body for current and historical take.
	if a.capture != nil {
		if _, err := a.Raw(ctx, material.Body); err != nil {
			return nil, "", fmt.Errorf("Could not fully preserve retrieval by body fingerprint: %w", err)
		}
	}
	return material, string(native.Body), nil
}

func (a Archive) nativeReceipt(ctx context.Context, row oh.Row, record oh.Record, ticket, input oh.Ref) (*NativeReview, error) {
	v := record.Entry.Verification
	if input == "" || v.Submission != ticket || v.After == nil {
		return nil, errors.New("The native verdict lacks a current material submission or receipt")
	}
	ref := v.After.Predicate.Output
	raw, err := a.Raw(ctx, ref)
	if err != nil {
		return nil, err
	}
	if v.Proof == nil {
		if v.Approved || v.After.Predicate.ExitCode == 0 || string(raw) != NativeUnproved {
			return nil, errors.New("This native verdict was not replayed and does not explicitly record the claim as unproved")
		}
	} else if oh.BytesDigest(v.Proof.Input) != input || v.Proof.Result != ref || !JSONObject(raw) {
		return nil, errors.New("Native verification does not match the manifest, verdict, or exact output")
	}
	return &NativeReview{Checker: row.Question.MaterialChecker, ReceiptRef: record.Ref, OutputRef: ref, Output: string(raw),
		Replayed: v.Proof != nil, Approved: v.Approved, By: v.By, Reason: v.Reason}, nil
}

func (d Detail) ReceiptID() oh.Ref {
	if d.Native != nil {
		return d.Native.ReceiptRef
	}
	return d.ReceiptRef
}

// NativeReceiptBytes returns the original, content-addressed verification entry,
// not an invented external receipt. Its stdout is separately addressable.
func NativeReceiptBytes(s oh.Snapshot, id string, ref oh.Ref) ([]byte, error) {
	q := questionRecord(s, id)
	if q.Entry.Question == nil || q.Entry.Question.MaterialChecker == "" {
		return nil, errors.New("This question has no native verification receipt")
	}
	for _, record := range s.Log {
		if record.Entry.Task == id && record.Rejection == "" && record.Entry.Verification != nil && record.Ref == ref {
			raw, err := json.Marshal(record.Entry)
			if err != nil || oh.BytesDigest(raw) != ref {
				return nil, errors.Join(errors.New("The native verification receipt fingerprint does not match"), err)
			}
			return raw, nil
		}
	}
	return nil, errors.New("This native verification receipt does not belong to this question")
}
