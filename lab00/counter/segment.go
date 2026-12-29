package counter

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"hash"
	"strconv"
)

// SegmentVersion identifies the raw segment and parent digest contract.
const SegmentVersion = "counter-segment/v1"

const (
	segmentCount = 8
	segmentFrame = len(`{"rule":,"segments":[]}`)
)

type segmentState struct {
	PC        string   `json:"pc"`
	Registers []string `json:"regs"`
	Steps     string   `json:"steps"`
	Cost      int      `json:"cost"`
	UsedPrior bool     `json:"used_prior"`
}

type segmentReply struct {
	Accepted    bool         `json:"accepted"`
	Verdict     string       `json:"verdict"`
	State       segmentState `json:"state"`
	Digest      string       `json:"digest"`
	DynamicWork int          `json:"dynamic_work"`
}

// CheckSegment revalidates rule and every raw ancestor before it verifies body.
// The caller supplies the actual ancestor order; a reported state or digest
// by itself grants no authority. Prefix replies do not settle the question.
func CheckSegment(problem, rule []byte, parents [][]byte, body []byte) (result []byte, err error) {
	stage := "problem"
	defer func() { residentReply(recover(), stage, &result, &err) }()
	machine := problemMachine(problem)
	stage = ""
	checkSegmentSize(rule, parents, body)

	stage = "rule"
	budget := residentBudget{}
	priorInput := readDocumentDepth(rule, residentDepth)
	budget.document(priorInput)
	priorRoot := priorInput.(map[string]any)
	if asString(priorRoot["machine"]) != machine {
		panic(decision{Code: "problem_machine", At: "machine"})
	}
	prior := checkCertificate(priorInput, nil, false)
	if prior.verdict != "rule" {
		panic(decision{Code: "relay_expected_rule"})
	}

	m, _ := Parse(machine) // problemMachine has checked the same string.
	c := checker{m: m, relay: &relayCheck{prior: prior, slot: -1, resident: true}}
	run := segmentExecution{machine: m, execution: newExecution(m)}
	digest := segmentRootDigest(problem, rule)
	var state segmentState
	var witness relayWitness
	usedPrior := false
	for i := 0; i <= len(parents); i++ {
		stage = "segment/" + strconv.Itoa(i)
		if run.pc == halt {
			panic(decision{Code: "segment_halted"})
		}
		raw := body
		if i < len(parents) {
			raw = parents[i]
		}
		input := readDocumentDepth(raw, residentDepth)
		var doc map[string]any
		if i == 0 {
			doc = object(input, "version", "macros", "actions")
			segmentVersion(doc)
			budget.definitions(doc["macros"], 8)
			residentCoefficients(doc["macros"])
			c.loadMacros(doc["macros"])
			if c.relay.slot < 0 {
				panic(decision{Code: "relay_missing_slot", At: "macros"})
			}
			c.relay.edges = make([][]int, len(c.macros))
			c.proveMacros()
			witness = c.newRelayWitness()
			witness.spend() // Same entry-leaf overhead as the unsplit witness.
		} else {
			doc = object(input, "version", "parent", "from", "actions")
			segmentVersion(doc)
			if asString(doc["parent"]) != hex.EncodeToString(digest[:]) {
				panic(decision{Code: "segment_parent", At: "parent"})
			}
			checkSegmentState(doc["from"], state)
		}
		actions := chargeSegment(doc["actions"], &budget, i == 0)
		before := run.steps.Uint64() // Each primitive consumes bounded dynamic work.
		run.actions(c.macros, c.relay, actions, point{})
		if run.steps.Uint64() <= before {
			panic(decision{Code: "segment_no_progress", At: "actions"})
		}
		if !usedPrior {
			usedPrior = witness.callsPrior(map[string]any{"steps": actions}, point{})
		}
		after := run.state("")
		if after.Stopped && !usedPrior {
			panic(decision{Code: "segment_unused_prior"})
		}
		state = segmentState{PC: after.PC, Registers: after.Registers, Steps: after.Steps, Cost: budget.actions, UsedPrior: usedPrior}
		digest = nextSegmentDigest(digest, raw)
	}
	verdict := "prefix"
	if run.pc == halt {
		verdict = "halts"
	}
	return json.Marshal(segmentReply{Accepted: true, Verdict: verdict, State: state, Digest: hex.EncodeToString(digest[:]), DynamicWork: run.work})
}

func checkSegmentSize(rule []byte, parents [][]byte, body []byte) {
	if len(parents) >= segmentCount {
		panic(residentLimit("segment_count"))
	}
	remaining := residentBytes - segmentFrame - len(parents)
	for _, input := range parents {
		if len(input) > remaining {
			panic(residentLimit("input_bytes"))
		}
		remaining -= len(input)
	}
	if len(rule) > remaining || len(body) > remaining-len(rule) {
		panic(residentLimit("input_bytes"))
	}
}

func segmentVersion(doc map[string]any) {
	if asString(doc["version"]) != SegmentVersion {
		panic(decision{Code: "segment_version", At: "version"})
	}
}

func chargeSegment(input any, budget *residentBudget, first bool) []any {
	actions, ok := input.([]any)
	if !ok {
		format()
	}
	if len(actions) == 0 {
		panic(decision{Code: "segment_empty", At: "actions"})
	}
	budget.nodes++
	budget.actions += len(actions) + 1
	if budget.nodes > residentNodes {
		panic(residentLimit("proof_nodes"))
	}
	// The first admission also pays for verifying A and defining the B
	// macro table. Subsequent segments pay only their own added actions.
	if len(actions)+1 > 64 || budget.actions > residentActions || (first && budget.actions > 64) {
		panic(residentLimit("proof_actions"))
	}
	residentCoefficients(actions)
	return actions
}

func checkSegmentState(input any, previous segmentState) {
	state := object(input, "pc", "regs", "steps", "cost", "used_prior")
	used, ok := state["used_prior"].(bool)
	regs := asArray(state["regs"], len(previous.Registers))
	if !ok || used != previous.UsedPrior || asString(state["pc"]) != previous.PC ||
		asString(state["steps"]) != previous.Steps || smallNumber(state["cost"], residentActions) != previous.Cost ||
		len(regs) != len(previous.Registers) {
		panic(decision{Code: "segment_state", At: "from"})
	}
	for i, register := range previous.Registers {
		if asString(regs[i]) != register {
			panic(decision{Code: "segment_state", At: "from"})
		}
	}
}

func segmentRootDigest(problem, rule []byte) [sha256.Size]byte {
	digest := sha256.New()
	segmentHashFrame(digest, []byte(SegmentVersion))
	segmentHashFrame(digest, problem)
	segmentHashFrame(digest, rule)
	return [sha256.Size]byte(digest.Sum(nil))
}

func nextSegmentDigest(parent [sha256.Size]byte, body []byte) [sha256.Size]byte {
	digest := sha256.New()
	_, _ = digest.Write(parent[:])
	segmentHashFrame(digest, body)
	return [sha256.Size]byte(digest.Sum(nil))
}

func segmentHashFrame(digest hash.Hash, input []byte) {
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(input))) // Already bounded by the input gates.
	_, _ = digest.Write(size[:])
	_, _ = digest.Write(input)
}
