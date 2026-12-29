package countercheck

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

func verifySegmentDecision(name, want string, result []byte, checkErr error) ([]byte, error) {
	if checkErr != nil {
		return nil, problemCheckError{message: name + ": " + segmentFailureMessage(result), cause: checkErr}
	}
	verdict, _ := segmentVerdict(result)
	if verdict == "" {
		return nil, fmt.Errorf("%s: the checker did not return a verifiable segment verdict", name)
	}
	if verdict != want {
		if verdict == "prefix" {
			return nil, fmt.Errorf("%s: only an extendable prefix was verified; halting was not established", name)
		}
		return nil, fmt.Errorf("%s: this segment reached a halt; use the terminal segment question type rather than submitting it as a prefix", name)
	}
	return result, nil
}

func segmentVerdict(result []byte) (string, SegmentSummary) {
	fields := decisionFields(result, "accepted", "verdict", "state", "digest", "dynamic_work")
	if len(fields) != 5 || !bytes.Equal(fields["accepted"], []byte("true")) {
		return "", SegmentSummary{}
	}
	var verdict, digest string
	if json.Unmarshal(fields["verdict"], &verdict) != nil ||
		json.Unmarshal(fields["digest"], &digest) != nil || len(digest) != 64 || strings.ToLower(digest) != digest {
		return "", SegmentSummary{}
	}
	work, err := strconv.ParseUint(string(fields["dynamic_work"]), 10, 32)
	_, digestErr := hex.DecodeString(digest)
	if err != nil || work < 1 || work > 1<<18 || digestErr != nil {
		return "", SegmentSummary{}
	}
	steps, usedPrior := segmentState(verdict, fields["state"])
	if steps == "" {
		return "", SegmentSummary{}
	}
	return verdict, SegmentSummary{ChainDigest: digest, Steps: steps, UsedPrior: usedPrior}
}

func segmentState(verdict string, data []byte) (steps string, usedPrior bool) {
	fields := decisionFields(data, "pc", "regs", "steps", "cost", "used_prior")
	if len(fields) != 5 {
		return "", false
	}
	var pc string
	var regs []string
	if json.Unmarshal(fields["pc"], &pc) != nil || json.Unmarshal(fields["steps"], &steps) != nil ||
		json.Unmarshal(fields["regs"], &regs) != nil || len(regs) == 0 || len(regs) > 8 {
		return "", false
	}
	cost, err := strconv.ParseUint(string(fields["cost"]), 10, 16)
	if err != nil || cost < 1 || cost > 256 || steps == "0" || !segmentDecimal(steps) {
		return "", false
	}
	for _, value := range regs {
		if !segmentDecimal(value) {
			return "", false
		}
	}
	used := string(fields["used_prior"])
	switch verdict {
	case "prefix":
		if len(pc) == 1 && pc[0] >= 'A' && pc[0] <= 'L' && (used == "true" || used == "false") {
			return steps, used == "true"
		}
	case "halts":
		if pc == "*" && used == "true" {
			return steps, true
		}
	}
	return "", false
}

func segmentDecimal(value string) bool {
	number, err := strconv.ParseUint(value, 10, 64)
	return err == nil && strconv.FormatUint(number, 10) == value
}

func segmentFailureMessage(result []byte) string {
	fields := decisionFields(result, "accepted", "code", "at", "limit", "step", "witness")
	var code string
	if bytes.Equal(fields["accepted"], []byte("false")) && json.Unmarshal(fields["code"], &code) == nil {
		switch code {
		case "segment_halted", "segment_parent", "segment_state", "segment_version",
			"segment_empty", "segment_no_progress", "segment_unused_prior":
			if fields["limit"] == nil {
				return "Verification failed (code=" + code + ")"
			}
		case "resident_limit":
			var limit string
			if fields["step"] == nil && fields["witness"] == nil && json.Unmarshal(fields["limit"], &limit) == nil &&
				(limit == "segment_count" || limit == "dynamic_work") {
				return "Verification did not finish (code=resident_limit, limit=" + limit + ")"
			}
		}
	}
	return problemFailureMessage(result)
}
