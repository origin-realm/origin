package precedent

import (
	"encoding/json"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/resident/countercheck"
)

func nativeRuleQuestion(q oh.Question) bool {
	return resident.IsProblemRule(q) ||
		resident.IsQuestion(q) && q.Material != "" && q.MaterialChecker == countercheck.Rule
}

func checkedNativeRule(s oh.Snapshot, d resident.Detail, target string, problemTarget bool) (Hint, bool) {
	if d.Task.Question.MaterialChecker == countercheck.Rule &&
		(d.Submission == nil || d.Submission.Body != d.OriginalRef) {
		return Hint{}, false
	}
	receipt, ok := nativeRuleReceipt(s, d)
	if !ok {
		return Hint{}, false
	}
	hint, ok := transferRule(d, target, receipt, problemTarget && resident.IsProblemRule(d.Task.Question))
	if !ok {
		return Hint{}, false
	}
	hint.ReceiptType = "native-world-verification"
	return hint, true
}

func nativeRuleReceipt(s oh.Snapshot, d resident.Detail) (oh.Ref, bool) {
	n := d.Native
	sub := d.Task.Submission
	if d.Task.Status != oh.Passed || n == nil || sub == nil || d.Submission == nil ||
		!n.Approved || !n.Replayed || n.Checker != d.Task.Question.MaterialChecker ||
		n.OutputRef != oh.BytesDigest([]byte(n.Output)) || !acceptedRule(n.Output) ||
		d.OriginalRef != d.Task.Question.Material || d.OriginalRef != d.Submission.Original ||
		d.OriginalRef != oh.BytesDigest([]byte(d.Original)) ||
		d.Submission.Body != oh.BytesDigest([]byte(d.Body)) {
		return "", false
	}
	raw, err := resident.NativeReceiptBytes(s, d.Task.Task, n.ReceiptRef)
	var entry oh.Entry
	if err != nil || json.Unmarshal(raw, &entry) != nil {
		return "", false
	}
	v := entry.Verification
	if entry.Task != d.Task.Task || v == nil || !v.Approved || v.Submission != d.Task.Ticket ||
		v.Proof == nil || v.After == nil || v.After.Predicate.ExitCode != 0 ||
		oh.BytesDigest(v.Proof.Input) != sub.CheckInput || v.Proof.Result != n.OutputRef ||
		v.After.Predicate.Output != n.OutputRef {
		return "", false
	}
	var manifest oh.MaterialManifest
	if json.Unmarshal(v.Proof.Input, &manifest) != nil || string(manifest.Original) != d.Original ||
		string(manifest.Body) != d.Body || manifest.Packet != d.Submission.Packet || len(manifest.Upstream) != 0 {
		return "", false
	}
	return n.ReceiptRef, true
}
