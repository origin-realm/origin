package countercheck

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

// SegmentVersion identifies the bounded concrete execution-segment contract.
const SegmentVersion = "counter-segment/v1"

const maxSegmentDepth = 8

// IsSegment reports whether name identifies an exact registered segment stage.
func IsSegment(name string) bool {
	_, depth := segmentStage(name)
	return depth != 0
}

// SegmentNeeds returns the exact required upstream checker, or "" for an
// unknown name. Only a prefix can be the parent of another segment.
func SegmentNeeds(name string) string {
	_, depth := segmentStage(name)
	switch depth {
	case 0:
		return ""
	case 1:
		return ProblemRule
	default:
		return segmentName("prefix", depth-1)
	}
}

func segmentStage(name string) (verdict string, depth int) {
	suffix, found := strings.CutPrefix(name, SegmentVersion+"/")
	if !found {
		return "", 0
	}
	verdict, text, found := strings.Cut(suffix, "/")
	if !found || (verdict != "prefix" && verdict != "halts") ||
		len(text) != 1 || text[0] < '1' || text[0] > '0'+maxSegmentDepth {
		return "", 0
	}
	return verdict, int(text[0] - '0')
}

func segmentName(verdict string, depth int) string {
	return SegmentVersion + "/" + verdict + "/" + strconv.Itoa(depth)
}

// SegmentRegistry uses the same-volume parent manifest already validated by
// the ledger. The lab rechecks A and every raw ancestor; neither the current
// fragment's parent digest nor its stated starting state supplies evidence.
func SegmentRegistry(
	version string,
	machine func([]byte) (string, error),
	segment func(problem, rule []byte, parents [][]byte, body []byte) ([]byte, error),
) map[string]oh.MaterialCheck {
	if version != SegmentVersion || machine == nil || segment == nil {
		return nil
	}
	checks := make(map[string]oh.MaterialCheck, 2*maxSegmentDepth)
	for depth := 1; depth <= maxSegmentDepth; depth++ {
		for _, verdict := range []string{"prefix", "halts"} {
			name := segmentName(verdict, depth)
			checks[name] = oh.MaterialCheck{
				Needs:         SegmentNeeds(name),
				MatchOriginal: true,
				Run: func(manifest oh.MaterialManifest, prior *oh.MaterialManifest) ([]byte, error) {
					if err := validateProblem(manifest.Original, machine); err != nil {
						return nil, fmt.Errorf("%s: %w", name, err)
					}
					if err := validateProofBody(manifest); err != nil {
						return nil, fmt.Errorf("%s: %w", name, err)
					}
					rule, parents, err := segmentInputs(manifest, prior, depth)
					if err != nil {
						return nil, fmt.Errorf("%s: %w", name, err)
					}
					result, err := segment(manifest.Original, rule, parents, manifest.Body)
					// The bounded lab reports its own unfinished sentinel first.
					// A successful reply still cannot exceed the versioned wire cap.
					if err == nil && !segmentEvidenceFits(rule, parents, manifest.Body) {
						return nil, fmt.Errorf("%s: A and all segments together exceed 16 KiB", name)
					}
					return verifySegmentDecision(name, verdict, result, err)
				},
			}
		}
	}
	return checks
}

func segmentInputs(manifest oh.MaterialManifest, prior *oh.MaterialManifest, depth int) ([]byte, [][]byte, error) {
	const unbound = "Missing a verified parent segment manifest for the same problem at the matching depth"
	use, ok := segmentUse(manifest)
	if !ok || prior == nil {
		return nil, nil, errors.New(unbound)
	}
	raw, err := json.Marshal(prior)
	if err != nil || !bytes.Equal(raw, use.Manifest) {
		return nil, nil, errors.New(unbound)
	}
	if err := checkSegmentEnvelope(manifest); err != nil {
		return nil, nil, err
	}
	current := *prior
	var parents [][]byte
	if depth > 1 {
		parents = make([][]byte, depth-1)
	}
	for i := depth - 1; i >= 0; i-- {
		if !bytes.Equal(current.Original, manifest.Original) ||
			!rules.ValidRef(current.Packet) || validateProofBody(current) != nil {
			return nil, nil, errors.New(unbound)
		}
		if i == 0 {
			if len(current.Upstream) != 0 {
				return nil, nil, errors.New(unbound)
			}
			return current.Body, parents, nil
		}
		parents[i-1] = current.Body
		use, ok := segmentUse(current)
		if !ok {
			return nil, nil, errors.New(unbound)
		}
		current, ok = decodeSegmentManifest(use.Manifest)
		if !ok {
			return nil, nil, errors.New(unbound)
		}
	}
	return nil, nil, errors.New(unbound)
}

func segmentUse(manifest oh.MaterialManifest) (oh.MaterialUse, bool) {
	if len(manifest.Upstream) != 1 {
		return oh.MaterialUse{}, false
	}
	use := manifest.Upstream[0]
	return use, use.Task != "" && rules.ValidRef(use.Submission) &&
		len(use.Manifest) != 0 && len(use.Manifest) <= oh.MaxMaterialManifestBytes
}

func decodeSegmentManifest(raw []byte) (oh.MaterialManifest, bool) {
	var manifest oh.MaterialManifest
	if json.Unmarshal(raw, &manifest) != nil {
		return manifest, false
	}
	encoded, err := json.Marshal(manifest)
	return manifest, err == nil && bytes.Equal(encoded, raw)
}

func checkSegmentEnvelope(manifest oh.MaterialManifest) error {
	const tooLarge = "The segment manifest including its ancestors exceeds %d bytes and cannot be saved or accepted"
	if len(manifest.Body) > oh.MaxMaterialManifestBytes {
		return fmt.Errorf(tooLarge, oh.MaxMaterialManifestBytes)
	}
	if manifest.Packet == "" {
		// Preview before claiming must reserve the same space as a real packet.
		manifest.Packet = oh.Ref(strings.Repeat("0", 64))
	}
	encoded, err := json.Marshal(manifest)
	if err != nil || len(encoded) > oh.MaxMaterialManifestBytes {
		return fmt.Errorf(tooLarge, oh.MaxMaterialManifestBytes)
	}
	return nil
}

func segmentEvidenceFits(rule []byte, parents [][]byte, body []byte) bool {
	remaining := (16 << 10) - len(`{"rule":,"segments":[]}`) - len(parents) - len(rule)
	for _, parent := range parents {
		remaining -= len(parent)
	}
	return len(body) <= remaining
}
