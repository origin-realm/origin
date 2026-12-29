package entry

import (
	"context"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/resident/countercheck"
)

// Use the same bounded implementations as oh. No request, ledger text, or
// environment setting can register a checker or choose a command to run.
var residenceNativeChecks, residenceNativeErr = resident.FixedNativeMaterialChecks()

type residenceNativeSource struct {
	Task          string `json:"task"`
	Step          int    `json:"step"`
	RecordRef     oh.Ref `json:"recordRef"`
	ReceiptRef    oh.Ref `json:"receiptRef"`
	SubmissionRef oh.Ref `json:"submissionRef"`
	CheckInputRef oh.Ref `json:"checkInputRef"`
	OriginalRef   oh.Ref `json:"originalRef"`
}

type residenceNativeProof struct {
	Checker       string                  `json:"checker"`
	Accepted      bool                    `json:"accepted"`
	Replayed      bool                    `json:"replayed"`
	Verdict       string                  `json:"verdict"`
	ReceiptRef    oh.Ref                  `json:"receiptRef"`
	OutputRef     oh.Ref                  `json:"outputRef"`
	SubmissionRef oh.Ref                  `json:"submissionRef"`
	CheckInputRef oh.Ref                  `json:"checkInputRef"`
	OriginalRef   oh.Ref                  `json:"originalRef"`
	Upstream      []residenceNativeSource `json:"upstream"`
	Segment       *residenceNativeSegment `json:"segment,omitempty"`
}

type residenceNativeSegment struct {
	Depth       int    `json:"depth"`
	ChainDigest oh.Ref `json:"chainDigest"`
	Steps       string `json:"steps"`
	UsedPrior   bool   `json:"usedPrior"`
}

type residenceNativeAntecedent struct {
	task    string
	checker string
	source  residenceNativeSource
}

// Called only after full ledger replay with the fixed registry and after
// resident.Check. DetailAt binds the accepted output and dependencies to this
// historical step rather than borrowing the task's current receipt or ticket.
func residenceNativeMaterial(ctx context.Context, archive resident.Archive, snapshot oh.Snapshot, row oh.Row,
	record oh.Record, antecedents map[oh.Ref]residenceNativeAntecedent) (Row, error) {
	material := Row{"originalRef": displayRef(row.Question.Material)}
	if entry := record.Entry; entry.Submission != nil {
		material["submissionMaterialRef"] = displayRef(entry.Submission.CheckInput)
	}
	verification := record.Entry.Verification
	if verification == nil || verification.Proof == nil || !verification.Approved || row.Status != oh.Passed || row.Submission == nil {
		return material, nil
	}
	detail, err := archive.DetailAt(ctx, snapshot, row, record.Step)
	if err != nil {
		return nil, err
	}
	native := detail.Native
	if native == nil || !native.Replayed || !native.Approved || native.ReceiptRef != record.Ref ||
		native.Checker != row.Question.MaterialChecker || detail.OriginalRef != row.Question.Material || row.Ticket != verification.Submission {
		return nil, invalidResidence()
	}
	for _, ref := range []oh.Ref{native.ReceiptRef, native.OutputRef, row.Ticket, row.Submission.CheckInput, detail.OriginalRef} {
		if displayRef(ref) == "" {
			return nil, invalidResidence()
		}
	}
	check, registered := residenceNativeChecks[native.Checker]
	decision, explained := countercheck.ExplainAccepted(native.Checker, []byte(native.Output))
	if !registered || check.Run == nil || !explained {
		return nil, invalidResidence()
	}
	proof := residenceNativeProof{Checker: native.Checker, Accepted: true, Replayed: true, Verdict: decision.Verdict,
		ReceiptRef: native.ReceiptRef, OutputRef: native.OutputRef, SubmissionRef: row.Ticket,
		CheckInputRef: row.Submission.CheckInput, OriginalRef: detail.OriginalRef, Upstream: []residenceNativeSource{}}
	if segment := decision.Segment; segment != nil {
		proof.Segment = &residenceNativeSegment{Depth: segment.Depth, ChainDigest: oh.Ref(segment.ChainDigest),
			Steps: segment.Steps, UsedPrior: segment.UsedPrior}
	}
	if check.Needs == "" {
		if len(detail.Upstream) != 0 {
			return nil, invalidResidence()
		}
	} else {
		if len(detail.Upstream) != 1 {
			return nil, invalidResidence()
		}
		use := detail.Upstream[0]
		prior, found := antecedents[use.Submission]
		if !found || prior.checker != check.Needs || prior.task != use.Task || prior.source.CheckInputRef != use.CheckInput || prior.source.Step >= record.Step {
			return nil, invalidResidence()
		}
		if check.MatchOriginal && prior.source.OriginalRef != proof.OriginalRef {
			return nil, invalidResidence()
		}
		proof.Upstream = append(proof.Upstream, prior.source)
	}
	if decision.Verdict == "rule" || decision.Verdict == "prefix" {
		antecedents[row.Ticket] = residenceNativeAntecedent{task: row.Task, checker: native.Checker, source: residenceNativeSource{
			Task: residenceTask(row.Task), Step: record.Step, RecordRef: record.Ref, ReceiptRef: native.ReceiptRef,
			SubmissionRef: row.Ticket, CheckInputRef: row.Submission.CheckInput, OriginalRef: detail.OriginalRef,
		}}
	}
	material["native"] = proof
	return material, nil
}
