package countercheck

import (
	"bytes"
	"encoding/json"
)

// Decision is a bounded summary of an already accepted checker output.
type Decision struct {
	Verdict string
	Segment *SegmentSummary
}

// SegmentSummary contains the public projection of a verified segment state.
type SegmentSummary struct {
	Depth       int
	ChainDigest string
	Steps       string
	UsedPrior   bool
}

// ExplainAccepted interprets an already accepted output for display. It does
// not run a checker or establish that the output was accepted.
func ExplainAccepted(checker string, output []byte) (Decision, bool) {
	want, depth := segmentStage(checker)
	if depth == 0 {
		verdict := basicVerdict(checker, output)
		return Decision{Verdict: verdict}, verdict != ""
	}
	verdict, summary := segmentVerdict(output)
	if verdict != want {
		return Decision{}, false
	}
	summary.Depth = depth
	return Decision{Verdict: verdict, Segment: &summary}, true
}

func basicVerdict(checker string, result []byte) string {
	fields := decisionFields(result, "accepted", "verdict")
	if len(fields) != 2 || !bytes.Equal(fields["accepted"], []byte("true")) {
		return ""
	}
	var verdict string
	if json.Unmarshal(fields["verdict"], &verdict) != nil {
		return ""
	}
	switch checker {
	case Rule, ProblemRule:
		if verdict == "rule" {
			return verdict
		}
	case Relay, ProblemRelay:
		if verdict == "halts" || verdict == "nonhalts" {
			return verdict
		}
	case PrefixHalts, PackedHalts:
		if verdict == "halts" {
			return verdict
		}
	}
	return ""
}
