package counter

import "encoding/json"

// ProblemVersion identifies the machine-bound counter question format.
const ProblemVersion = "counter-problem/v1"

const (
	problemBytes    = 1 << 10
	problemContract = "counter.check/v1"
)

type problemRejection string

func (p problemRejection) Error() string { return ProblemVersion + ": " + string(p) }
func (p problemRejection) Unwrap() error { return ErrRejected }

// ProblemMachine reads the sole machine from a bounded counter problem.
// Malformed questions are rejected; unsupported sizes are unfinished.
func ProblemMachine(problem []byte) (machine string, err error) {
	defer func() {
		switch caught := recover().(type) {
		case nil:
		case residentLimit:
			err = caught
		case decision:
			err = problemRejection(caught.Code)
		default:
			panic(caught)
		}
	}()
	return problemMachine(problem), nil
}

func problemMachine(problem []byte) string {
	if len(problem) > problemBytes {
		panic(residentLimit("problem_bytes"))
	}
	question := object(readDocument(problem), "contract", "machine")
	if asString(question["contract"]) != problemContract {
		panic(decision{Code: "problem_contract", At: "contract"})
	}
	text := asString(question["machine"])
	m, err := Parse(text)
	if err != nil {
		panic(decision{Code: "machine", At: "machine"})
	}
	if m.Instructions() > 12 || m.size > 8 {
		panic(residentLimit("machine_size"))
	}
	return text
}

// CheckProblemRule checks that body proves a reachable, positive iteration
// of its selected rule on the exact machine given by problem.
func CheckProblemRule(problem, body []byte) ([]byte, error) {
	return checkProblemRule(problem, body, false)
}

func checkProblemRule(problem, body []byte, feedback bool) (result []byte, err error) {
	stage := "problem"
	defer func() { residentReply(recover(), stage, &result, &err) }()
	machine := problemMachine(problem)
	stage = "rule"
	if len(body) > residentBytes {
		panic(residentLimit("input_bytes"))
	}
	requireProblemMachine(body, machine)
	result, err = checkResident(body, feedback)
	if err == nil && problemVerdict(result) != "rule" {
		panic(decision{Code: "problem_expected_rule"})
	}
	return result, err
}

// CheckProblemRelay checks both pieces against the exact question machine.
// Success settles halting or nonhalting, not merely another reachable rule.
func CheckProblemRelay(problem, rule, body []byte) ([]byte, error) {
	return checkProblemRelay(problem, rule, body, false)
}

func checkProblemRelay(problem, rule, body []byte, feedback bool) (result []byte, err error) {
	stage := "problem"
	defer func() { relayFeedbackReply(recover(), stage, feedback, &result, &err) }()
	machine := problemMachine(problem)
	available := residentBytes - residentRelayFrame
	if len(rule) > available || len(body) > available-len(rule) {
		stage = ""
		panic(residentLimit("input_bytes"))
	}
	stage = "rule"
	requireProblemMachine(rule, machine)
	stage = "proof"
	requireProblemMachine(body, machine)
	result, err = checkResidentRelay(rule, body, feedback)
	if err == nil {
		verdict := problemVerdict(result)
		if verdict != "halts" && verdict != "nonhalts" {
			panic(decision{Code: "problem_expected_terminal"})
		}
	}
	return result, err
}

func requireProblemMachine(input []byte, machine string) {
	// Read one complete fragment under the resident parser limits; the
	// existing checker still owns all proof syntax and arithmetic.
	body, ok := readDocumentDepth(input, residentDepth).(map[string]any)
	if !ok {
		format()
	}
	if asString(body["machine"]) != machine {
		panic(decision{Code: "problem_machine", At: "machine"})
	}
}

func problemVerdict(result []byte) string {
	var outcome struct{ Verdict string }
	// Only called on successful checker replies.
	_ = json.Unmarshal(result, &outcome)
	return outcome.Verdict
}
