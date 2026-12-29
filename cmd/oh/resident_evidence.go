package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode/utf8"

	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const (
	evidenceMaxFiles = resident.BodyEvidenceMaxFiles
	evidenceMaxRaw   = resident.BodyEvidenceMaxRaw
	evidenceMaxBody  = resident.BodyEvidenceMaxBody
	evidenceVersion  = resident.BodyEvidenceVersion
	evidenceNotice   = resident.BodyEvidenceNotice
)

var (
	errEvidenceTakeFlags = errors.New("Specify --include-evidence exactly once, with no value, and only with --material replay --submission <full-submission-ticket> --export-dir <new-local-absolute-directory>")
	errEvidenceFlags     = errors.New("Only ordinary human-reviewed primary materials submissions can include supporting evidence. Supply --body and at most 16 --evidence entries of the form label=local-absolute-file-path. Use a label of 1 to 32 ASCII characters: start with a letter or digit, followed only by letters, digits, underscores (_), or hyphens (-). Labels must be unique, ignoring case. Example: --evidence 'proof-1=<local-absolute-file-path>'")
	errEvidenceInput     = errors.New("The submission body or an evidence attachment is unreadable, is not a verifiable regular local file, or exceeds a size limit. Nothing was submitted")
	errEvidenceContent   = errors.New("The body must be nonempty UTF-8. Neither the body nor its attachments may contain suspected credentials. Nothing was submitted")
	errEvidenceBody      = errors.New("This ticket's actual body has no fully verifiable evidence trailer. Nothing was written")
)

func isEvidenceOption(arg, name string) bool {
	option, _, _ := strings.Cut(arg, "=")
	return option == "--"+name || option == "-"+name
}

func submissionEvidenceOption(arg string) bool { return isEvidenceOption(arg, "evidence") }
func takeEvidenceOption(arg string) bool       { return isEvidenceOption(arg, "include-evidence") }

func singleTakeEvidenceFlag(args []string) bool {
	count := 0
	for _, arg := range args {
		if takeEvidenceOption(arg) {
			if arg != "--include-evidence" {
				return false
			}
			count++
		}
	}
	return count == 1
}

func evidenceQuestion(q oh.Question, original string) bool {
	return resident.EvidenceQuestion(q, original)
}

func (cmd command) residentEvidenceEligible(s oh.Snapshot, detail resident.Detail) bool {
	if !cmd.materialOnly || !cmd.explicitLedger || cmd.parentDir != "" ||
		!evidenceQuestion(detail.Task.Question, detail.Original) {
		return false
	}
	// The material volume was checked before dispatch. resident.Check skips
	// non-resident rows, but fixed-checker resident rows are valid neighbors.
	for _, row := range s.Rows() {
		if !resident.IsQuestion(row.Question) {
			return false
		}
	}
	return true
}

func (cmd command) submitEvidenceBody(s oh.Snapshot, detail resident.Detail, o residentOptions) ([]byte, error) {
	if !cmd.residentEvidenceEligible(s, detail) {
		return nil, errEvidenceFlags
	}
	claim := detail.Task.Claim
	if claim == nil || strings.TrimSpace(claim.Model) == "" || !sameResidentActor(o.by, claim.By) {
		return nil, errors.New("The current claim packet does not belong to this seat and family. No evidence was read")
	}
	return makeEvidenceBody(o.body, o.evidence)
}

// A read offer never stages files. It names only the exact pending or reviewed
// ticket whose existing body encoding passed the same check as explicit take.
func (cmd command) residentTakeEvidenceCommand(s oh.Snapshot, detail resident.Detail) string {
	row := detail.Task
	ticket := row.Ticket
	if _, continued := s.Continuation(); continued || ticket == "" || detail.Submission == nil ||
		!strings.Contains(detail.Body, evidenceNotice) || !cmd.residentEvidenceEligible(s, detail) {
		return ""
	}
	if row.Status == oh.Pending {
		if s.ReviewTicket(row.Task) != ticket {
			return ""
		}
	} else if detail.Receipt == nil || detail.Receipt.Submission != ticket ||
		detail.Receipt.Contract != "" || detail.ReceiptRef == "" {
		return ""
	}
	if _, info := residentScopeDirectory(cmd.dir); info == nil {
		return ""
	}
	// Archive.Detail already checked the full body's digest. The notice
	// only avoids parsing plain answers; the canonical split is decisive.
	if _, _, err := splitEvidenceBody([]byte(detail.Body)); err != nil {
		return ""
	}
	return cmd.residentLedgerCommand() + " replay" + residentPickShellFlag("--submission", string(ticket)) +
		" --export-dir " + residentPromptPath("Enter the absolute path to a new local extraction directory outside the volume") + " --include-evidence"
}

func makeEvidenceBody(bodyPath string, specs []string) ([]byte, error) {
	if len(specs) == 0 || len(specs) > evidenceMaxFiles {
		return nil, errEvidenceFlags
	}
	labels := make(map[string]bool, len(specs))
	paths := make([]string, len(specs))
	files := make([]resident.BodyEvidenceFile, len(specs))
	for i, spec := range specs {
		label, file, ok := strings.Cut(spec, "=")
		key := strings.ToLower(label)
		if !ok || !resident.ValidBodyEvidenceLabel(label) || labels[key] {
			return nil, errEvidenceFlags
		}
		labels[key], paths[i], files[i].Label = true, file, label
	}
	answer, err := readEvidenceFile(bodyPath, evidenceMaxBody)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(answer) || len(bytes.TrimSpace(answer)) == 0 || seatbudget.ContainsCredential(string(answer), "") {
		return nil, errEvidenceContent
	}
	left := evidenceMaxRaw
	for i, path := range paths {
		raw, err := readEvidenceFile(path, left)
		if err != nil {
			return nil, err
		}
		if seatbudget.ContainsCredential(string(raw), "") {
			return nil, errEvidenceContent
		}
		files[i].Bytes, files[i].SHA256, files[i].Data = len(raw), oh.BytesDigest(raw), raw
		left -= len(raw)
	}
	appendix := resident.BodyEvidence{Version: evidenceVersion, AnswerBytes: len(answer),
		AnswerSHA256: oh.BytesDigest(answer), Files: files}
	line, err := json.Marshal(appendix)
	if err != nil || len(answer)+len(evidenceNotice)+len(line)+1 > evidenceMaxBody {
		return nil, errEvidenceInput
	}
	body := append(answer, evidenceNotice...)
	body = append(body, line...)
	return append(body, '\n'), nil
}

func readEvidenceFile(path string, limit int) ([]byte, error) {
	clean := residentCarryPath(path)
	if clean == "" || clean != filepath.FromSlash(path) {
		return nil, errEvidenceInput
	}
	f, err := timeline.OpenPortableFile(filepath.Dir(clean), filepath.Base(clean))
	if err != nil {
		return nil, errEvidenceInput
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if errors.Join(err, timeline.RecheckPortableFile(f), f.Close()) != nil || len(raw) > limit {
		return nil, errEvidenceInput
	}
	if raw == nil {
		raw = []byte{} // JSON encodes an empty byte string, not null.
	}
	return raw, nil
}

func splitEvidenceBody(body []byte) ([]byte, resident.BodyEvidence, error) {
	answer, appendix, err := resident.SplitBodyEvidence(body)
	if err != nil {
		return nil, appendix, errEvidenceBody
	}
	return answer, appendix, nil
}

func stageEvidenceFiles(ticket replayedSubmission, stage string) error {
	body, err := readEvidenceFile(filepath.Join(stage, "body.bin"), evidenceMaxBody)
	if err != nil || oh.BytesDigest(body) != ticket.Materials.Body {
		return errEvidenceBody
	}
	answer, appendix, err := splitEvidenceBody(body)
	if err != nil {
		return err
	}
	type evidenceOutput struct {
		File   string `json:"file"`
		Label  string `json:"label"`
		Bytes  int    `json:"bytes"`
		SHA256 oh.Ref `json:"sha256"`
	}
	mapping := struct {
		Submission   oh.Ref           `json:"submission"`
		BodySHA256   oh.Ref           `json:"bodySha256"`
		AnswerFile   string           `json:"answerFile"`
		AnswerBytes  int              `json:"answerBytes"`
		AnswerSHA256 oh.Ref           `json:"answerSha256"`
		Files        []evidenceOutput `json:"files"`
		Meaning      string           `json:"meaning"`
	}{
		Submission: ticket.Submission, BodySHA256: ticket.Materials.Body, AnswerFile: "answer.bin",
		AnswerBytes: appendix.AnswerBytes, AnswerSHA256: appendix.AnswerSHA256,
		Meaning: "These bytes were extracted from the verified complete body of this ticket. This establishes neither origin nor authorization and is not a review verdict.",
	}
	if saveResidentBytes(filepath.Join(stage, mapping.AnswerFile), answer) != nil {
		return errEvidenceBody
	}
	for i, item := range appendix.Files {
		name := fmt.Sprintf("evidence-%02d.bin", i+1)
		if saveResidentBytes(filepath.Join(stage, name), item.Data) != nil {
			return errEvidenceBody
		}
		mapping.Files = append(mapping.Files, evidenceOutput{name, item.Label, item.Bytes, item.SHA256})
	}
	raw, err := json.Marshal(mapping)
	if err != nil || saveResidentBytes(filepath.Join(stage, "evidence.json"), append(raw, '\n')) != nil {
		return errEvidenceBody
	}
	return nil
}
