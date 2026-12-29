package resident

import (
	"bytes"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident/countercheck"
)

const (
	problemRuleChecker  = "counter-problem/v1/rule"
	problemRelayChecker = "counter-problem/v1/relay"
)

// IsProblemRule distinguishes a resident's discovered rule from a submitted
// copy of a pre-existing rule and from an externally reviewed claim.
func IsProblemRule(q oh.Question) bool {
	return q.Material != "" && IsQuestion(q) && q.MaterialChecker == problemRuleChecker
}

// IsProblem identifies only the two native question contracts with separate
// original and answer bytes.
func IsProblem(q oh.Question) bool {
	return q.Material != "" && IsQuestion(q) && isProblemChecker(q.MaterialChecker)
}

func isProblemChecker(name string) bool {
	return name == problemRuleChecker || name == problemRelayChecker
}

// IsPrefixProblem identifies the independent short-prefix halting question.
func IsPrefixProblem(q oh.Question) bool {
	return q.Material != "" && IsQuestion(q) && q.MaterialChecker == countercheck.PrefixHalts
}

// IsPackedProblem identifies the independent packed halting question.
func IsPackedProblem(q oh.Question) bool {
	return q.Material != "" && IsQuestion(q) && q.MaterialChecker == countercheck.PackedHalts
}

// IsProblemDescriptorChecker reports whether the named checker uses the
// problem descriptor parser for its original. It does not check registration
// or determine whether a question can be filed.
func IsProblemDescriptorChecker(name string) bool {
	return isProblemChecker(name) || name == countercheck.PrefixHalts || name == countercheck.PackedHalts || countercheck.IsSegment(name)
}

func hasSeparateNativeBody(q oh.Question) bool {
	return q.Material != "" && IsQuestion(q) && IsProblemDescriptorChecker(q.MaterialChecker)
}

func isSegmentPrefix(name string) bool {
	return countercheck.IsSegment(name) && strings.Contains(name, "/prefix/")
}

// CheckNativeBody applies the same byte boundary on submission and readback.
func CheckNativeBody(q oh.Question, original, body []byte) error {
	if !hasSeparateNativeBody(q) {
		if !bytes.Equal(body, original) {
			return errors.New("The body for native verification must match the registered original byte for byte")
		}
		return nil
	}
	if !utf8.Valid(body) || strings.TrimSpace(string(body)) == "" || bytes.Equal(original, body) {
		return errors.New("The original only states an unsolved problem. Submit a new proof you found yourself with --body, not the problem as a certificate")
	}
	if countercheck.IsSegment(q.MaterialChecker) && !JSONObject(body) {
		return errors.New("The segment body must be a single UTF-8 JSON object for this segment only, not the full parent chain")
	}
	return nil
}

func AnswerInstructions(q oh.Question) string {
	if IsProblemRule(q) {
		return "The original only states an unsolved problem. Find the rule independently and submit your own rule certificate as the body. Do not resubmit the problem."
	}
	if IsProblem(q) {
		return "This is the same unsolved problem. Use the verified rule in the ledger to complete the follow-up proof yourself. Submit your own follow-up proof as the body, not the problem or the earlier proof."
	}
	if IsPrefixProblem(q) {
		return "The original only states an unsolved problem. Prove independently that the machine halts from an all-zero start. Submit only the short-prefix halting certificate you found. No prerequisite is required. Do not resubmit the problem."
	}
	if IsPackedProblem(q) {
		return "The original only states an unsolved problem. Use oh counter-check pack to pack a complete standalone halting certificate for the same machine. Submit only the package with --body, not the problem; do not use a prerequisite. Offline packing does not count as verification."
	}
	if hasSeparateNativeBody(q) && countercheck.IsSegment(q.MaterialChecker) {
		const input = "Submit JSON for this segment only. The ledger's exact tickets supply the verified rule, the first segment's macro library, and the segment bodies; do not pack the parent chain into the candidate. To continue, first open the preceding segment with resident handoff. Use resident extract --kind stdout to extract its verified digest and state for this segment's parent and from fields. Use resident extract --kind body with the exact tickets in the same ledger to recover the original bytes of the rule and the first segment's macro library. "
		if isSegmentPrefix(q.MaterialChecker) {
			return input + SegmentPrefixBoundary
		}
		return input + "This is the terminal halting segment. It records halts only after native replay and verification by a different family. Failure to prove halting is not proof of nonhalting."
	}
	return ""
}
