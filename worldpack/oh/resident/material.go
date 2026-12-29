// Package resident reads the materials bound to manual Oh resident entries.
// It does not run a model, a validator, or a command from a question.
package resident

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/nous/resident/dlc"
	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/rules"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const (
	CheckName     = "oh-resident-external-v1"
	MaterialScope = ".oh-resident-material"
	maxMaterial   = 2 << 20
	Boundary      = "A reviewer from a different family reports the external verdict and exit code. If there is a receipt, only its binding to the material and tickets is checked here; the external verifier is not rerun. A nonzero exit code means the claim was not proved, not that it was disproved."
)

type Packet struct {
	Task            string   `json:"task"`
	Question        oh.Ref   `json:"question"`
	Original        oh.Ref   `json:"originalSha256"`
	PriorSubmission oh.Ref   `json:"priorSubmission,omitempty"`
	PriorReceipt    oh.Ref   `json:"priorReceipt,omitempty"`
	Upstream        []oh.Use `json:"upstream,omitempty"`
	Commit          string   `json:"commit,omitempty"`
	Tree            string   `json:"tree,omitempty"`
}

type Submission struct {
	Original oh.Ref   `json:"originalSha256"`
	Body     oh.Ref   `json:"bodySha256"`
	Packet   oh.Ref   `json:"packetSha256,omitempty"`
	Upstream []oh.Use `json:"upstream,omitempty"`
}

type Receipt struct {
	Task       string   `json:"task"`
	Submission oh.Ref   `json:"submission"`
	Commit     string   `json:"commit,omitempty"`
	Tree       string   `json:"tree,omitempty"`
	Input      oh.Ref   `json:"submissionMaterialSha256"`
	Stdout     oh.Ref   `json:"stdoutSha256"`
	Exit       int      `json:"reportedExit"`
	Approved   bool     `json:"reviewerApproved"`
	By         oh.Actor `json:"reviewer"`
	Reason     string   `json:"reason"`
	Contract   string   `json:"contract,omitempty"`
}

type UpstreamLink struct {
	oh.Use
	Body   oh.Ref          `json:"bodySha256,omitempty"`
	Take   string          `json:"takeBody,omitempty"`
	Parent *ParentEvidence `json:"parent,omitempty"`
}

type Detail struct {
	Task        oh.Row          `json:"task"`
	Contract    string          `json:"contract,omitempty"`
	OriginalRef oh.Ref          `json:"originalSha256"`
	Original    string          `json:"original"`
	Packet      *Packet         `json:"claimPacket,omitempty"`
	Submission  *Submission     `json:"submissionMaterial,omitempty"`
	Body        string          `json:"body,omitempty"`
	Answer      string          `json:"answerInstructions,omitempty"`
	ReceiptRef  oh.Ref          `json:"externalReceiptSha256,omitempty"`
	Receipt     *Receipt        `json:"externalReceipt,omitempty"`
	Stdout      string          `json:"reportedStdout,omitempty"`
	Native      *NativeReview   `json:"nativeReview,omitempty"`
	Upstream    []UpstreamLink  `json:"upstreamMaterials,omitempty"`
	Boundary    string          `json:"meaning"`
	QuestionRef oh.Ref          `json:"questionRef"`
	Parent      *ParentEvidence `json:"parent,omitempty"`
}

type Archive struct {
	objects *dlc.Archive
	capture *materialCapture
}

// Open opens the existing materials directory without creating or writing anything.
func Open(dir string) (Archive, error) { return open(dir, false) }

// Create enables an operator to add materials to a trusted local Oh volume.
func Create(dir string) (Archive, error) { return open(dir, true) }

func open(dir string, create bool) (Archive, error) {
	dir = filepath.Join(dir, "materials", "resident")
	if create {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return Archive{}, err
		}
	}
	store, err := dlc.OpenArchive(dir, maxMaterial)
	if err != nil {
		return Archive{}, fmt.Errorf("Could not open the resident originals archive: %w", err)
	}
	return Archive{objects: store}, nil
}

var errMaterialCredential = errors.New("The material may contain credentials; it was not saved")

func (a Archive) Put(ctx context.Context, raw []byte) (oh.Ref, error) {
	if seatbudget.ContainsCredential(string(raw), "") {
		return "", errMaterialCredential
	}
	return a.putVerifiedBytes(ctx, raw)
}

func (a Archive) putVerifiedBytes(ctx context.Context, raw []byte) (oh.Ref, error) {
	ref := oh.BytesDigest(raw)
	return ref, a.objects.Put(ctx, bridge.Digest("sha256:"+string(ref)), bytes.NewReader(raw))
}

func (a Archive) PutJSON(ctx context.Context, v any) (oh.Ref, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return a.Put(ctx, raw)
}

func (a Archive) Raw(ctx context.Context, ref oh.Ref) ([]byte, error) {
	return a.raw(ctx, ref, false)
}

func (a Archive) raw(ctx context.Context, ref oh.Ref, metadata bool) ([]byte, error) {
	var f *os.File
	var err error
	if a.capture == nil {
		f, err = a.objects.Open(ctx, bridge.Digest("sha256:"+string(ref)))
	} else {
		f, err = a.capture.openObject(ctx, ref)
	}
	if err != nil {
		return nil, fmt.Errorf("Could not verify material %s: %w", ref, err)
	}
	defer f.Close()
	raw, err := ReadBytes(f)
	if err != nil {
		return nil, err
	}
	if oh.BytesDigest(raw) != ref {
		return nil, fmt.Errorf("Material %s changed while it was being read", ref)
	}
	if a.capture != nil {
		if err := timeline.RecheckPortableFile(f); err != nil {
			return nil, fmt.Errorf("Could not verify material %s: %w", ref, err)
		}
		a.capture.record(ref, metadata)
	}
	return raw, nil
}

func (a Archive) decode(ctx context.Context, ref oh.Ref, v any) error {
	metadata := false
	if a.capture != nil {
		switch v.(type) {
		case *Packet, *Submission, *Receipt:
			metadata = true
		}
	}
	raw, err := a.raw(ctx, ref, metadata)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if !JSONObject(raw) || decoder.Decode(v) != nil {
		return fmt.Errorf("Resident material %s is not a valid object", ref)
	}
	return nil
}

func ReadBytes(r io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxMaterial+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxMaterial || !utf8.Valid(raw) {
		return nil, errors.New("Material must be UTF-8 and at most 2 MiB per item")
	}
	return raw, nil
}

func JSONObject(raw []byte) bool {
	data := bytes.TrimSpace(raw)
	return len(data) != 0 && data[0] == '{' && utf8.Valid(raw) && json.Valid(raw)
}

// JSONValue recognizes a complete JSON value, including arrays and scalars.
// It classifies export names without modifying the original bytes.
func JSONValue(raw []byte) bool {
	return utf8.Valid(raw) && json.Valid(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf}))
}

func questionRecord(s oh.Snapshot, id string) oh.Record {
	for _, record := range s.Log {
		if record.Entry.Task == id && record.Rejection == "" && record.Entry.Question != nil {
			return record
		}
	}
	return oh.Record{}
}

func (a Archive) packet(ctx context.Context, detail Detail, ref oh.Ref) (*Packet, error) {
	var packet Packet
	if err := a.decode(ctx, ref, &packet); err != nil {
		return nil, err
	}
	if packet.Task != detail.Task.Task || packet.Question != detail.QuestionRef || packet.Original != detail.OriginalRef {
		return nil, errors.New("The claim packet does not match the original for this question")
	}
	return &packet, nil
}

func (a Archive) Links(ctx context.Context, s oh.Snapshot, uses []oh.Use) ([]UpstreamLink, error) {
	var links []UpstreamLink
	for _, use := range uses {
		if upstream, ok := inheritedRow(s, use.Task); ok {
			var openParent archiveOpener
			if a.capture != nil {
				openParent = a.capture.openParent
			}
			proof, err := readInheritedProofFrom(ctx, s, upstream, openParent)
			if err != nil {
				return nil, err
			}
			if proof.use != use {
				return nil, fmt.Errorf("wrong inherited submission: %q", use.Task)
			}
			links = append(links, proof.link())
			continue
		}
		link := UpstreamLink{Use: use}
		q := questionRecord(s, use.Task)
		if _, continued := s.Continuation(); continued && q.Entry.Question == nil {
			return nil, fmt.Errorf("missing dependency in current page: %q", use.Task)
		}
		if q.Entry.Question != nil && IsQuestion(*q.Entry.Question) {
			for _, record := range s.Log {
				sub := record.Entry.Submission
				if record.Rejection != "" || record.Entry.Task != use.Task || sub == nil ||
					rules.SubmissionTicket(record.Step, q.Ref, record.Ref) != use.Submission {
					continue
				}
				if q.Entry.Question.Material != "" && (use.CheckInput == "" || use.CheckInput != sub.CheckInput) {
					return nil, fmt.Errorf("The material submission fingerprint for prerequisite %s does not match", use.Task)
				}
				var material Submission
				if q.Entry.Question.MaterialChecker != "" {
					var native oh.MaterialManifest
					if err := a.decode(ctx, sub.CheckInput, &native); err != nil {
						return nil, err
					}
					material.Body = oh.BytesDigest(native.Body)
				} else {
					if err := a.decode(ctx, sub.CheckInput, &material); err != nil {
						return nil, err
					}
				}
				if _, err := a.Raw(ctx, material.Body); err != nil {
					return nil, err
				}
				link.Body = material.Body
				link.Take = fmt.Sprintf("resident extract --id %q --kind body --ref %s --out <new-file>", use.Task, link.Body)
				break
			}
			if link.Body == "" {
				return nil, fmt.Errorf("Could not find the submission ticket for prerequisite %s: %s", use.Task, use.Submission)
			}
		}
		links = append(links, link)
	}
	return links, nil
}

func (a Archive) HistoricalRef(ctx context.Context, s oh.Snapshot, id, kind string, ref oh.Ref) error {
	q := questionRecord(s, id)
	native := q.Entry.Question != nil && q.Entry.Question.MaterialChecker != ""
	for _, record := range s.Log {
		if record.Entry.Task != id || record.Rejection != "" {
			continue
		}
		if sub := record.Entry.Submission; sub != nil && kind == "body" {
			if native {
				var manifest oh.MaterialManifest
				if err := a.decode(ctx, sub.CheckInput, &manifest); err != nil {
					return err
				}
				if oh.BytesDigest(manifest.Body) == ref {
					return nil
				}
				continue
			}
			var material Submission
			if err := a.decode(ctx, sub.CheckInput, &material); err != nil {
				return err
			}
			if material.Body == ref {
				return nil
			}
		}
		if v := record.Entry.Verification; v != nil && v.After != nil {
			if native {
				if kind == "receipt" && record.Ref == ref || kind == "stdout" && v.After.Predicate.Output == ref {
					return nil
				}
				continue
			}
			if kind == "receipt" && v.After.Predicate.Output == ref {
				return nil
			}
			if kind == "stdout" {
				var receipt Receipt
				if err := a.decode(ctx, v.After.Predicate.Output, &receipt); err != nil {
					return err
				}
				if receipt.Stdout == ref {
					return nil
				}
			}
		}
	}
	return errors.New("This material fingerprint is not registered under the selected kind for this question")
}

func (d Detail) Uses() []oh.Use {
	if d.Packet != nil {
		return d.Packet.Upstream
	}
	if d.Submission != nil {
		return d.Submission.Upstream
	}
	return nil
}

func IsQuestion(q oh.Question) bool {
	return len(q.Check) > 0 && q.Check[0] == CheckName
}

func OnlyMaterial(q oh.Question) bool {
	return IsQuestion(q) && len(q.Scope) == 1 && q.Scope[0] == MaterialScope
}
