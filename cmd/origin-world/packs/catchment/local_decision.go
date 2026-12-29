//origin:resident

package catchment

import (
	"fmt"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

func LocalDecisionProgram() (pack.World, timeline.ScopedLaw, pack.LocalDecisionSeat) {
	world, law := WriterProgram()
	return world, law, pack.LocalDecisionSeat{
		Question:      localChoice,
		Prior:         priorLocalDecision,
		ReplyEvidence: priorReplyEvidence,
		Binding:       "catchment-keeper/v1",
		NativeRecord:  true,
	}
}

func priorLocalDecision(step int, input []byte) string {
	proof := priorReplyEvidence(step, input)
	if proof.Action == "" {
		return ""
	}
	return fmt.Sprintf("Direct resident response: %s (reply_digest=%s)", proof.Action, proof.ReplyDigest)
}

func priorReplyEvidence(step int, input []byte) pack.LocalReplyEvidence {
	answer, err := readResidentAnswer(input)
	if err != nil || answer == nil || answer.Step != step || answer.Choice == "" || answer.ReplyDigest == "" {
		return pack.LocalReplyEvidence{}
	}
	return pack.LocalReplyEvidence{Action: answer.Choice, ReplyDigest: string(answer.ReplyDigest)}
}
