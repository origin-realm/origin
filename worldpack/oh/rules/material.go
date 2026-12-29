package rules

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// MaxMaterialManifestBytes bounds replay below a native timeline record's
// limit, including the additional JSON encoding of proof bytes.
const MaxMaterialManifestBytes = 256 << 10

type MaterialManifest struct {
	Original []byte        `json:"original"`
	Body     []byte        `json:"body"`
	Packet   Ref           `json:"packet"`
	Upstream []MaterialUse `json:"upstream,omitempty"`
}

type MaterialUse struct {
	Task       string `json:"task"`
	Submission Ref    `json:"submission"`
	Manifest   []byte `json:"manifest"`
}

type MaterialCheck struct {
	Needs          Ref
	Run            func(MaterialManifest, *MaterialManifest) ([]byte, error)
	SeparateAnswer bool
	MatchOriginal  bool
}

func (s *State) materialDependency(needs []Ref, source Ref, checker MaterialCheck) (*Task, bool) {
	if checker.Needs == "" {
		return nil, len(needs) == 0
	}
	if len(needs) != 1 {
		return nil, false
	}
	upstream := s.Tasks[needs[0]]
	return upstream, upstream != nil && upstream.Material != "" && upstream.MaterialChecker == checker.Needs &&
		(!checker.MatchOriginal || upstream.Material == source)
}

func decodeMaterial(input []byte) (MaterialManifest, bool) {
	var m MaterialManifest
	if len(input) > MaxMaterialManifestBytes || json.Unmarshal(input, &m) != nil ||
		len(m.Original) == 0 || len(m.Body) == 0 || !ValidRef(m.Packet) {
		return m, false
	}
	// The same bytes are stored and checked. Reject duplicate/unknown fields
	// and alternate serializations rather than silently projecting them out.
	encoded, err := json.Marshal(m)
	return m, err == nil && bytes.Equal(encoded, input)
}

func (s *State) verifyMaterial(task *Task, f Facts, check MaterialCheck) string {
	if f.Proof == nil {
		return "material-manifest-mismatch"
	}
	result, reason, _ := s.materialResult(task, f.Proof.Input, check)
	if reason != "" {
		return reason
	}
	if BytesDigest(result) != f.Proof.Result || f.Proof.Result != f.Output {
		return "material-recomputation-mismatch"
	}
	return ""
}

// MaterialResult is the same deterministic calculation used by replay; it
// retains a checker's error for the caller to report as rejection or unfinished.
func (s *State) MaterialResult(task *Task, input []byte, check MaterialCheck) ([]byte, error) {
	if task == nil || task.MaterialChecker == "" || task.Submission == "" || task.Expired != "" || task.Blocked != "" {
		return nil, fmt.Errorf("no current checked material submission")
	}
	result, reason, err := s.materialResult(task, input, check)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", reason, err)
	}
	if reason != "" {
		return nil, fmt.Errorf("%s", reason)
	}
	return result, nil
}

func (s *State) materialResult(task *Task, input []byte, check MaterialCheck) ([]byte, string, error) {
	if check.Run == nil {
		return nil, "unknown-material-checker", nil
	}
	if len(input) > MaxMaterialManifestBytes || BytesDigest(input) != task.CheckInput {
		return nil, "material-manifest-mismatch", nil
	}
	m, ok := decodeMaterial(input)
	if !ok || BytesDigest(m.Original) != task.Material || m.Packet != task.SubmissionPacket {
		return nil, "material-manifest-mismatch", nil
	}
	upstream, ok := s.materialDependency(task.Needs, task.Material, check)
	if !ok || len(m.Upstream) != len(task.Needs) {
		return nil, "material-precedent-mismatch", nil
	}
	var precedent *MaterialManifest
	if upstream == nil {
		if !check.SeparateAnswer && !bytes.Equal(m.Body, m.Original) {
			return nil, "material-original-mismatch", nil
		}
	} else {
		use := m.Upstream[0]
		if !upstream.Passed() || BytesDigest([]byte(use.Task)) != task.Needs[0] ||
			use.Submission != upstream.Ticket || BytesDigest(use.Manifest) != upstream.CheckInput {
			return nil, "material-precedent-mismatch", nil
		}
		original, ok := decodeMaterial(use.Manifest)
		if !ok || (check.MatchOriginal && BytesDigest(original.Original) != task.Material) {
			return nil, "material-precedent-mismatch", nil
		}
		precedent = &original
	}
	result, err := check.Run(m, precedent)
	if err != nil || len(result) == 0 {
		return nil, "material-recomputation-mismatch", err
	}
	return result, "", nil
}
