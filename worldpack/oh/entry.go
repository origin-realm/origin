// Package oh is the ORIGIN world for version-bound acceptance.
package oh

import (
	"encoding/hex"
	"encoding/json"
	"path"
	"slices"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh/rules"
)

type Ref = rules.Ref
type Kind = rules.Kind

const (
	Fix      = rules.Fix
	Feature  = rules.Feature
	Refactor = rules.Refactor
	Research = rules.Research
)

type Actor struct {
	Name   string `json:"name"`
	Family string `json:"family"`
}

func (a Actor) valid() bool {
	return strings.TrimSpace(a.Name) != "" && strings.TrimSpace(a.Family) != ""
}

// Entry holds the full material for exactly one action. Uses are derived
// from accepted submissions; neither they nor the status are writer inputs.
type Entry struct {
	Task         string        `json:"task"`
	Question     *Question     `json:"question,omitempty"`
	Submission   *Submission   `json:"submission,omitempty"`
	Verification *Verification `json:"verification,omitempty"`
	Waste        *Waste        `json:"waste,omitempty"`
	Claim        *Claim        `json:"claim,omitempty"`
	Release      *Release      `json:"release,omitempty"`
	Page         Ref           `json:"page,omitempty"`
	Continuation *PageSource   `json:"continuation,omitempty"`
}

type Claim struct {
	By     Actor  `json:"by"`
	Model  string `json:"model"`
	Packet Ref    `json:"packet"`
}

// Release records the human authorization to assign work. The host, not
// the offline reducer, is responsible for authenticating it and spending.
type Release struct {
	Households  int      `json:"households"`
	Families    []string `json:"families"`
	MaxUSDCents int64    `json:"maxUsdCents"`
	DecidedBy   string   `json:"decidedBy"`
}

type Question struct {
	Words       string   `json:"words"`
	Kind        Kind     `json:"kind"`
	Check       []string `json:"check"`
	Base        string   `json:"base,omitempty"`
	RedContains string   `json:"redContains,omitempty"`
	RedExit     int      `json:"redExit,omitempty"`
	Scope       []string `json:"scope"`
	Needs       []string `json:"needs,omitempty"`
	Checker     string   `json:"checker,omitempty"`
	// Material addresses the original bytes of a repository-free research task.
	// An omitted material identifies a Git task, including all old questions.
	Material Ref `json:"material,omitempty"`
	// MaterialChecker names a versioned material validator, separate from Checker.
	MaterialChecker string `json:"materialChecker,omitempty"`
}

func (q Question) FailureCode() int {
	if q.RedExit == 0 {
		return 1
	}
	return q.RedExit
}

type Submission struct {
	Commit     string `json:"commit"`
	Tree       string `json:"tree"`
	Scope      Ref    `json:"scope"`
	By         Actor  `json:"by"`
	CheckInput Ref    `json:"checkInput,omitempty"`
	Claim      Ref    `json:"claim,omitempty"`
}

type Verification struct {
	Submission Ref          `json:"submission"`
	Commit     string       `json:"commit"`
	Tree       string       `json:"tree"`
	By         Actor        `json:"by"`
	DecidedBy  string       `json:"decidedBy"`
	Approved   bool         `json:"approved"`
	Reason     string       `json:"reason"`
	After      *Receipt     `json:"after,omitempty"`
	Before     *Receipt     `json:"before,omitempty"`
	BeforeRed  bool         `json:"beforeRed"`
	Proof      *ReplayProof `json:"proof,omitempty"`
}

type Waste struct {
	Submission Ref    `json:"submission,omitempty"`
	Claim      Ref    `json:"claim,omitempty"`
	At         string `json:"at,omitempty"`
	Scope      Ref    `json:"scope,omitempty"`
	By         Actor  `json:"by,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

const (
	statementType = "https://in-toto.io/Statement/v1"
	testResult    = "https://in-toto.io/attestation/test-result/v0.1"
)

type Resource struct {
	Name   string            `json:"name,omitempty"`
	Digest map[string]string `json:"digest"`
}

type Receipt struct {
	Type          string     `json:"_type"`
	Subject       []Resource `json:"subject"`
	PredicateType string     `json:"predicateType"`
	Predicate     Predicate  `json:"predicate"`
}

type Predicate struct {
	Result        string     `json:"result"`
	Configuration []Resource `json:"configuration"`
	PassedTests   []string   `json:"passedTests,omitempty"`
	FailedTests   []string   `json:"failedTests,omitempty"`
	// Oh's extension fields keep the actual invocation alongside the result.
	Command  []string `json:"ohCommand"`
	ExitCode int      `json:"ohExitCode"`
	Output   Ref      `json:"ohOutputSha256"`
}

func NewReceipt(commit, tree string, command []string, code int, output Ref) Receipt {
	return newReceipt(Resource{Digest: map[string]string{"gitCommit": commit, "gitTree": tree}}, command, code, output)
}

// NewMaterialReceipt attests to checking the submitted manifest, not a Git
// commit or tree. The subject is the CheckInput of the reviewed submission.
func NewMaterialReceipt(subject Ref, check []string, exit int, output Ref) Receipt {
	return newReceipt(Resource{Digest: map[string]string{"sha256": string(subject)}}, check, exit, output)
}

func newReceipt(subject Resource, command []string, code int, output Ref) Receipt {
	p := Predicate{Command: slices.Clone(command), ExitCode: code, Output: output,
		Configuration: []Resource{{Name: "check argv", Digest: map[string]string{"sha256": string(Digest(command))}}}}
	if code == 0 {
		p.Result, p.PassedTests = "PASSED", []string{"check"}
	} else {
		p.Result, p.FailedTests = "FAILED", []string{"check"}
	}
	return Receipt{Type: statementType, PredicateType: testResult, Predicate: p, Subject: []Resource{subject}}
}

func (r Receipt) subject() (commit, tree string) {
	if len(r.Subject) == 1 {
		return r.Subject[0].Digest["gitCommit"], r.Subject[0].Digest["gitTree"]
	}
	return "", ""
}

func (r Receipt) valid() bool {
	commit, tree := r.subject()
	if !gitID(commit) || !gitID(tree) || r.Predicate.ExitCode < 0 ||
		!validRef(r.Predicate.Output) || len(r.Predicate.Command) == 0 {
		return false
	}
	return Digest(r) == Digest(NewReceipt(commit, tree, r.Predicate.Command, r.Predicate.ExitCode, r.Predicate.Output))
}

func (r Receipt) materialSubject() Ref {
	p := r.Predicate
	if len(r.Subject) != 1 || p.ExitCode < 0 || !validRef(p.Output) || len(p.Command) == 0 {
		return ""
	}
	subject := Ref(r.Subject[0].Digest["sha256"])
	if !validRef(subject) || Digest(r) != Digest(NewMaterialReceipt(subject, p.Command, p.ExitCode, p.Output)) {
		return ""
	}
	return subject
}

// Digest addresses JSON material; BytesDigest addresses the original bytes,
// including command output and an unmodified Git scope listing.
func Digest(v any) Ref {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err) // Only JSON types are supplied by the world.
	}
	return hash(data)
}

func BytesDigest(data []byte) Ref { return hash(data) }
func hash(data []byte) Ref        { return rules.BytesDigest(data) }
func entryRef(e Entry) Ref        { return Digest(e) }

func isHex(text string) bool {
	_, err := hex.DecodeString(text)
	return err == nil && text == strings.ToLower(text)
}

func gitID(id string) bool { return (len(id) == 40 || len(id) == 64) && isHex(id) }
func validRef(id Ref) bool { return len(id) == 64 && isHex(string(id)) }

func identity(text string) Ref { return hash([]byte(strings.ToLower(strings.TrimSpace(text)))) }

func validScope(scope []string) bool {
	for _, p := range scope {
		if p == "" || p != path.Clean(p) || path.IsAbs(p) ||
			p == ".." || strings.HasPrefix(p, "../") || strings.ContainsAny(p, "\\\x00") {
			return false
		}
	}
	return true
}
