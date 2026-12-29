package counter

import (
	"encoding/json"
	"fmt"
)

// ProblemFeedback checks an author's submission using the ordinary problem
// checks. A nil rule requests a standalone rule check; a non-nil rule
// requests a relay. Only a width error in body may receive extra detail.
func ProblemFeedback(problem, rule, body []byte) ([]byte, error) {
	if rule == nil {
		return checkProblemRule(problem, body, true)
	}
	return checkProblemRelay(problem, rule, body, true)
}

type widthFeedback struct {
	Accepted bool   `json:"accepted"`
	Code     string `json:"code"`
	Field    string `json:"field"`
	Expected int    `json:"expected"`
	Actual   int    `json:"actual"`
}

// Only these checker-owned locations are allowed on the feedback wire. No
// component of the field comes from the certificate's text or object keys.
func definitionField(macro bool, macroIndex, shapeIndex int, member string, register int) string {
	if register < 0 || register >= 8 {
		return ""
	}
	if macro && macroIndex >= 0 && macroIndex < 8 && (member == "regs" || member == "end") {
		return fmt.Sprintf("macros[%d].%s[%d]", macroIndex, member, register)
	}
	if !macro && shapeIndex >= 0 && shapeIndex < 4 && member == "regs" {
		return fmt.Sprintf("shapes[%d].regs[%d]", shapeIndex, register)
	}
	return ""
}

// The prior fragment belongs to someone else. Trial feedback keeps only the
// upstream code and stage, never its positions, witness or resource details.
func relayFeedbackReply(caught any, stage string, feedback bool, result *[]byte, err *error) {
	if feedback && stage == "rule" {
		switch prior := caught.(type) {
		case decision:
			caught = decision{Code: prior.Code}
		case widthFeedback:
			caught = decision{Code: "format"}
		case residentLimit:
			*result, _ = json.Marshal(decision{Code: "resident_limit", At: "rule"})
			*err = residentLimit("prior")
			return
		}
	}
	residentReply(caught, stage, result, err)
}
