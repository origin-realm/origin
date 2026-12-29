package counter

import (
	"errors"
	"fmt"
)

// PackedVersion identifies transport of an independent, budgeted halting proof.
const PackedVersion = "counter-packed/v1"

// CheckProblemPackedOriginal checks exact original bytes supplied by the
// protected transport reader. It does not accept the compressed envelope.
func CheckProblemPackedOriginal(problem, original []byte) ([]byte, error) {
	return checkBudgetedHalt(problem, original)
}

// PackedBudgetHint explains a known budget code without exposing submitted
// text or guessing which bound was reached when the code covers several.
func PackedBudgetHint(err error) string {
	var limit residentLimit
	if !errors.As(err, &limit) {
		return ""
	}
	switch limit {
	case "proof_actions":
		return fmt.Sprintf("Top-level action limits: %d per macro proof leaf, %d at entry, %d in the entire certificate",
			haltBudgetLeafActions, haltBudgetEntry, haltBudgetActions)
	case "proof_nodes":
		return fmt.Sprintf("Proof structure limits: %d levels of macro proof splits, %d nodes in the entire certificate",
			haltBudgetSplitDepth, haltBudgetNodes)
	case "problem_bytes":
		return fmt.Sprintf("Original problem size limit: %d bytes", problemBytes)
	case "input_bytes":
		return fmt.Sprintf("Unpacked original certificate size limit: %d bytes", haltBudgetBytes)
	case "json_depth":
		return fmt.Sprintf("Original certificate JSON depth limit: %d levels", residentDepth)
	case "budget_tokens":
		return fmt.Sprintf("Total JSON values and keys limit: %d per certificate", haltBudgetTokens)
	case "budget_calls":
		return fmt.Sprintf("Macro call limit: %d per certificate", haltBudgetCalls)
	case "budget_work":
		return fmt.Sprintf("Main check work limit: %d budget units", haltBudgetCheckWork)
	case "budget_refusal":
		return fmt.Sprintf("Rejection witness work limit: %d budget units", haltBudgetRefusalWork)
	case "budget_value_bits":
		return fmt.Sprintf("Checked value width limit: %d bits", haltBudgetValueBits)
	}
	return ""
}
