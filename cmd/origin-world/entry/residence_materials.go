package entry

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

// The caller has already run resident.Check over this very snapshot. Read
// only digest-identified resident objects through the same archive, not a
// second cut or a path from the browser. A changed object fails its digest.
func residenceMaterials(ctx context.Context, dir string, snapshot oh.Snapshot, local bool) (map[int]Row, error) {
	archive, err := resident.Open(dir)
	if err != nil {
		return nil, err
	}
	result := make(map[int]Row)
	originals := make(map[string]Row)
	antecedents := make(map[oh.Ref]residenceNativeAntecedent)
	for _, record := range snapshot.Log {
		if record.Rejection != "" {
			continue
		}
		row, exists := snapshot.RowAt(record.Step, record.Entry.Task)
		if !exists || !resident.IsQuestion(row.Question) {
			continue
		}
		if row.Question.MaterialChecker != "" {
			material, err := residenceNativeMaterial(ctx, archive, snapshot, row, record, antecedents)
			if err != nil {
				return nil, err
			}
			result[record.Step] = material
			continue
		}
		if q := filedQuestion(record); q != nil && !local {
			material := Row{"originalRef": displayRef(q.Material)}
			originals[row.Task], result[record.Step] = material, material
			continue
		}
		material, err := residenceMaterial(ctx, archive, record.Entry)
		if err != nil {
			return nil, err
		}
		if len(material) != 0 {
			if record.Entry.Question != nil {
				if local && filedQuestion(record) != nil {
					material["pageNoteSource"] = true
				}
				originals[row.Task] = material
			} else if original := originals[row.Task]; original != nil {
				material["originalRef"] = original["originalRef"]
				material["originalFields"] = original["originalFields"]
			}
			if !local && row.Question.Material != "" {
				delete(material, "bodyFields")
			}
			result[record.Step] = material
		}
	}
	return result, nil
}

func residenceMaterial(ctx context.Context, archive resident.Archive, entry oh.Entry) (Row, error) {
	switch {
	case entry.Question != nil:
		ref := oh.Ref(entry.Question.Check[1]) // already bound by resident.Check
		raw, err := archive.Raw(ctx, ref)
		if err != nil {
			return nil, err
		}
		return Row{"originalRef": displayRef(ref), "originalFields": residenceOriginalFields(raw)}, nil
	case entry.Claim != nil:
		ref := entry.Claim.Packet
		var packet resident.Packet
		if err := readResidenceMaterial(ctx, archive, ref, &packet); err != nil {
			return nil, err
		}
		return Row{"packetRef": displayRef(ref), "originalRef": displayRef(packet.Original),
			"priorSubmissionRef": displayRef(packet.PriorSubmission), "priorReceiptRef": displayRef(packet.PriorReceipt),
			"upstream": residenceUses(packet.Upstream)}, nil
	case entry.Submission != nil:
		ref := entry.Submission.CheckInput
		var submission resident.Submission
		if err := readResidenceMaterial(ctx, archive, ref, &submission); err != nil {
			return nil, err
		}
		raw, err := archive.Raw(ctx, submission.Body)
		if err != nil {
			return nil, err
		}
		return Row{"submissionMaterialRef": displayRef(ref), "originalRef": displayRef(submission.Original),
			"packetRef": displayRef(submission.Packet), "bodyRef": displayRef(submission.Body),
			"bodyFields": residenceOriginalFields(raw)}, nil
	case entry.Verification != nil:
		ref := entry.Verification.After.Predicate.Output // checked external receipt
		var receipt resident.Receipt
		if err := readResidenceMaterial(ctx, archive, ref, &receipt); err != nil {
			return nil, err
		}
		raw, err := archive.Raw(ctx, receipt.Stdout)
		if err != nil {
			return nil, err
		}
		fields := residenceReportFields(raw)
		result := Row{"receiptRef": displayRef(ref), "stdoutRef": displayRef(receipt.Stdout), "reportedFields": fields}
		if receipt.Contract != "" && resident.KnownContract(receipt.Contract) {
			result["reportContract"] = receipt.Contract
		}
		for field, key := range map[string]string{"accepted": "reportedAccepted", "code": "reportedCode", "verdict": "reportedVerdict"} {
			if value, ok := fields[field]; ok {
				result[key] = value
			}
		}
		return result, nil
	}
	return nil, nil
}

func readResidenceMaterial(ctx context.Context, archive resident.Archive, ref oh.Ref, value any) error {
	raw, err := archive.Raw(ctx, ref)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, value)
}

func residenceObject(raw []byte) map[string]json.RawMessage {
	if object(raw) != nil {
		return nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	return fields
}

func residenceOriginalFields(raw []byte) Row {
	fields := residenceObject(raw)
	if residenceString(fields["machine"]) == "" || !residenceStatsSegments(fields["segments"]) {
		return nil
	}
	for key := range fields {
		switch key {
		case "initialArtifact", "fixedProgram", "phase", "halted", "initialActiveRules", "initialBoardEntries", "initialSeconds", "segments", "boardSwitchRounds", "seconds", "ruleCount", "machine":
		default:
			// An object with an unfamiliar shape must not be classified as
			// a run tally just because it happens to have three counts.
			return nil
		}
	}
	result := Row{}
	seconds := string(fields["seconds"])
	if n, err := strconv.ParseFloat(seconds, 64); err == nil && n >= 0 && n <= 1<<53 {
		result["seconds"] = json.Number(seconds)
	}
	addResidenceCount(result, "ruleCount", fields["ruleCount"])
	addResidenceCount(result, "boardSwitchRounds", fields["boardSwitchRounds"])
	if len(result) != 3 {
		return nil
	}
	return result
}

func residenceStatsSegments(value json.RawMessage) bool {
	var segments [][]json.RawMessage
	if json.Unmarshal(value, &segments) != nil || len(segments) == 0 {
		return false
	}
	for _, segment := range segments {
		if len(segment) != 3 || residenceString(segment[0]) == "" {
			return false
		}
		for _, position := range []int{1, 2} {
			if _, err := strconv.ParseUint(string(segment[position]), 10, 53); err != nil {
				return false
			}
		}
	}
	return true
}

func residenceReportFields(raw []byte) Row {
	fields := residenceObject(raw)
	result := Row{}
	addResidenceBool(result, "accepted", fields["accepted"])
	// These are displayable external report values, never the Oh judgment.
	// In particular an exit of zero does not change the resident's verdict.
	switch code := residenceString(fields["code"]); code {
	case "format":
		result["code"] = code
	}
	switch verdict := residenceString(fields["verdict"]); verdict {
	case "rule", "halts", "nonhalts":
		result["verdict"] = verdict
	}
	addResidenceMachineIDs(result, fields)
	return result
}

func addResidenceBool(display Row, key string, value json.RawMessage) {
	switch string(value) {
	case "true":
		display[key] = true
	case "false":
		display[key] = false
	}
}

func addResidenceCount(display Row, key string, value json.RawMessage) {
	if n, err := strconv.ParseUint(string(value), 10, 53); err == nil {
		display[key] = n
	}
}

func addResidenceMachineIDs(display Row, fields map[string]json.RawMessage) {
	for _, key := range []string{"machine", "machineId", "machine_id"} {
		addResidenceCount(display, key, fields[key])
		label := residenceString(fields[key])
		if _, err := strconv.ParseUint(label, 10, 32); err == nil {
			display[key] = label
		}
	}
}

func residenceString(value json.RawMessage) string {
	var text string
	_ = json.Unmarshal(value, &text)
	return text
}
