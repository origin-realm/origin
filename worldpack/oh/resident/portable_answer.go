package resident

import (
	"strings"
	"unicode/utf8"

	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
)

// Portable review recognizes the safe answer boundary but never exposes or
// extracts attachment payloads.
const portableEvidenceMaxLine = 512 << 10 // enough for base64, labels, and metadata

func portableAnswer(body string) (string, bool) {
	if len(body) > maxMaterial || !utf8.ValidString(body) || strings.TrimSpace(body) == "" {
		return "", false
	}
	if !possibleEvidenceEnvelope(body) {
		// Archive verification checks identity and integrity, not whether
		// historical text is suitable to expose in a new comparison.
		if seatbudget.ContainsCredential(body, "") {
			return "", false
		}
		return body, true
	}

	end, last, ok := bodyEvidenceBounds(body)
	if !ok || len(body)-1-last > portableEvidenceMaxLine {
		return "", false
	}
	answer := body[:end]
	if strings.TrimSpace(answer) == "" || possibleEvidenceEnvelope(answer) || seatbudget.ContainsCredential(answer, "") {
		return "", false
	}

	appendix, ok := decodeBodyEvidence([]byte(body[last:len(body)-1]), []byte(answer))
	if !ok || !validBodyEvidenceFiles(appendix.Files) {
		return "", false
	}
	return answer, true
}

func possibleEvidenceEnvelope(body string) bool {
	return strings.Contains(body, bodyEvidenceHeading) || strings.Contains(body, "oh-body-evidence/") ||
		(strings.Contains(body, `"answerBytes"`) && strings.Contains(body, `"answerSha256"`) && strings.Contains(body, `"files"`))
}
