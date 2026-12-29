package resident

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
	"github.com/origin-realm/origin/worldpack/oh"
)

const (
	BodyEvidenceMaxFiles = 16
	BodyEvidenceMaxRaw   = 256 << 10
	BodyEvidenceMaxBody  = 2 << 20
	BodyEvidenceVersion  = "oh-body-evidence/v1"
	bodyEvidenceHeading  = "Evidence appendix: the original evidence included in this submission body"
	BodyEvidenceNotice   = "\n\n" + bodyEvidenceHeading + ". The inclusion of this evidence does not indicate verification or grant permission.\n"
)

var (
	bodyEvidenceLabel = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$")
	errBodyEvidence   = errors.New("The submission body has no verifiable evidence appendix on its final line")
)

type BodyEvidenceFile struct {
	Label  string `json:"label"`
	Bytes  int    `json:"bytes"`
	SHA256 oh.Ref `json:"sha256"`
	Data   []byte `json:"data"`
}

type BodyEvidence struct {
	Version      string             `json:"version"`
	AnswerBytes  int                `json:"answerBytes"`
	AnswerSHA256 oh.Ref             `json:"answerSha256"`
	Files        []BodyEvidenceFile `json:"files"`
}

func ValidBodyEvidenceLabel(label string) bool { return bodyEvidenceLabel.MatchString(label) }

// SplitBodyEvidence verifies the canonical --evidence body encoding.
// The answer and raw files are data only; decoding does not verify a work
// receipt, disclose a local pathname, or grant authority to use a file.
func SplitBodyEvidence(body []byte) ([]byte, BodyEvidence, error) {
	var appendix BodyEvidence
	if len(body) > BodyEvidenceMaxBody {
		return nil, appendix, errBodyEvidence
	}
	end, last, ok := bodyEvidenceBounds(body)
	if !ok {
		return nil, appendix, errBodyEvidence
	}
	prefix := body[:end]
	if !utf8.Valid(prefix) || len(bytes.TrimSpace(prefix)) == 0 {
		return nil, appendix, errBodyEvidence
	}
	appendix, ok = decodeBodyEvidence(body[last:len(body)-1], prefix)
	if !ok || seatbudget.ContainsCredential(string(prefix), "") || !validBodyEvidenceFiles(appendix.Files) {
		return nil, appendix, errBodyEvidence
	}
	return prefix, appendix, nil
}

// Find the answer and the final JSON line without copying the whole body.
func bodyEvidenceBounds[T ~string | ~[]byte](body T) (end, last int, ok bool) {
	if len(body) == 0 || body[len(body)-1] != '\n' {
		return 0, 0, false
	}
	last = len(body) - 1
	for last > 0 && body[last-1] != '\n' {
		last--
	}
	end = last - len(BodyEvidenceNotice)
	return end, last, end >= 0 && string(body[end:last]) == BodyEvidenceNotice
}

func decodeBodyEvidence(line, answer []byte) (BodyEvidence, bool) {
	var appendix BodyEvidence
	if json.Unmarshal(line, &appendix) != nil || appendix.Version != BodyEvidenceVersion ||
		appendix.AnswerBytes != len(answer) || appendix.AnswerSHA256 != oh.BytesDigest(answer) ||
		len(appendix.Files) == 0 || len(appendix.Files) > BodyEvidenceMaxFiles {
		return appendix, false
	}
	canonical, err := json.Marshal(appendix)
	return appendix, err == nil && bytes.Equal(line, canonical)
}

func validBodyEvidenceFiles(files []BodyEvidenceFile) bool {
	labels := make(map[string]bool, len(files))
	left := BodyEvidenceMaxRaw
	for _, item := range files {
		key := strings.ToLower(item.Label)
		if !ValidBodyEvidenceLabel(item.Label) || labels[key] || item.Data == nil ||
			item.Bytes != len(item.Data) || item.Bytes > left || item.SHA256 != oh.BytesDigest(item.Data) ||
			seatbudget.ContainsCredential(string(item.Data), "") {
			return false
		}
		labels[key] = true
		left -= item.Bytes
	}
	return true
}
