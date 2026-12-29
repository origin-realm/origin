package resident

import (
	"context"
	"encoding/json"
	"strings"

	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
	"github.com/origin-realm/origin/worldpack/oh"
)

// putWorkMetadata preserves the exact packet or manifest bytes. A collision
// with the free-text guard can be reconsidered only in the typed Task slots
// of these ordinary-material records, never in arbitrary archived JSON.
func (a Archive) putWorkMetadata(ctx context.Context, record any) (oh.Ref, error) {
	switch record.(type) {
	case Packet, Submission, Receipt:
	default:
		return a.PutJSON(ctx, record)
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return "", err
	}
	return a.putWorkMetadataBytes(ctx, raw)
}

func (a Archive) putWorkMetadataBytes(ctx context.Context, raw []byte) (oh.Ref, error) {
	if seatbudget.ContainsCredential(string(raw), "") && workMetadataHasCredential(raw, true) {
		return "", errMaterialCredential
	}
	return a.putVerifiedBytes(ctx, raw)
}

func workMetadataHasCredential(raw []byte, top bool) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return true
	}
	for name, value := range fields {
		switch {
		case name == "task":
			if workTaskHasCredential(value) {
				return true
			}
		case top && name == "upstream":
			var uses []json.RawMessage
			if json.Unmarshal(value, &uses) != nil {
				return true
			}
			for _, use := range uses {
				if workMetadataHasCredential(use, false) {
					return true
				}
			}
		default:
			if seatbudget.ContainsCredential(string(value), "") {
				return true
			}
		}
	}
	return false
}

func workTaskHasCredential(raw json.RawMessage) bool {
	var id string
	if json.Unmarshal(raw, &id) != nil || !lowercaseWorkSlug(id) {
		return seatbudget.ContainsCredential(string(raw), "")
	}
	// Of the sensitive forms recognized by the free-text guard, only sk-
	// can occur in this ASCII word grammar. At a token boundary give the
	// existing guard the ENTIRE original suffix, including its hyphens.
	// Do not reinterpret the end of a word such as desk as a key prefix.
	for suffix := id; ; {
		word, rest, more := strings.Cut(suffix, "-")
		if !more {
			return false
		}
		if word == "sk" && seatbudget.ContainsCredential(suffix, "") {
			return true
		}
		suffix = rest
	}
}

func lowercaseWorkSlug(id string) bool {
	if id == "" {
		return false
	}
	previousDash := true
	for i := range len(id) {
		ch := id[i]
		if ch == '-' && !previousDash {
			previousDash = true
		} else if ch >= 'a' && ch <= 'z' {
			previousDash = false
		} else {
			return false
		}
	}
	return !previousDash
}
