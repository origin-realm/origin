package contract

import (
	"errors"
	"fmt"
)

type Question struct {
	ExperimentID   string      `json:"experiment_id"`
	ClaimID        string      `json:"claim_id"`
	Prompt         ArtifactRef `json:"prompt"`
	SourcePacket   ArtifactRef `json:"source_packet"`
	Protocol       ArtifactRef `json:"protocol"`
	FrozenManifest ArtifactRef `json:"frozen_manifest"`
}

func (Question) kind() RecordKind       { return KindQuestion }
func (Question) dependencies() []Digest { return nil }
func (q Question) validate(meta Meta) error {
	if err := requireRole(meta, RoleAuthor); err != nil {
		return err
	}
	if !identifier.MatchString(q.ExperimentID) || !identifier.MatchString(q.ClaimID) {
		return errors.New("question requires stable experiment and claim identifiers")
	}
	return validateArtifacts(q.Prompt, q.SourcePacket, q.Protocol, q.FrozenManifest)
}

// Attempt is the single model-usage record for one logical execution attempt.
// Review, rederive, and judge records refer here for evidence of their call.
type Attempt struct {
	Request Request `json:"request"`
	Result  Result  `json:"result"`
}

func (Attempt) kind() RecordKind         { return KindAttempt }
func (a Attempt) dependencies() []Digest { return []Digest{a.Request.Key.QuestionID} }
func (a Attempt) validate(meta Meta) error {
	if meta.Position.BatchID != a.Request.Key.BatchID {
		return errors.New("attempt batch differs from request")
	}
	if err := requireRole(meta, a.Request.Key.Role); err != nil {
		return err
	}
	return a.Result.Validate(a.Request)
}

type Outcome string

const (
	OutcomeAgree         Outcome = "agree"
	OutcomePartial       Outcome = "partial"
	OutcomeConflict      Outcome = "conflict"
	OutcomeSourceMissing Outcome = "source-missing"
	OutcomeUnresolved    Outcome = "unresolved"
)

func (outcome Outcome) factual() bool {
	switch outcome {
	case OutcomeAgree, OutcomePartial, OutcomeConflict, OutcomeSourceMissing:
		return true
	default:
		return false
	}
}

type Review struct {
	QuestionID Digest      `json:"question_id"`
	AttemptID  Digest      `json:"attempt_id"`
	Candidates []Digest    `json:"candidates"`
	Outcome    Outcome     `json:"outcome"`
	NeedsJudge bool        `json:"needs_judge"`
	Reason     ArtifactRef `json:"reason"`
}

func (Review) kind() RecordKind { return KindReview }
func (r Review) dependencies() []Digest {
	return append([]Digest{r.QuestionID, r.AttemptID}, r.Candidates...)
}
func (r Review) validate(meta Meta) error {
	if err := requireRole(meta, RoleReviewer); err != nil {
		return err
	}
	if !r.Outcome.factual() || (r.Outcome != OutcomeAgree && !r.NeedsJudge) {
		return errors.New("review requires a factual candidate and escalation for non-agreement")
	}
	if len(r.Candidates) == 0 {
		return errors.New("review requires evidence candidates")
	}
	if err := validateReferences(r.dependencies()); err != nil {
		return err
	}
	return r.Reason.Validate()
}

type Rederive struct {
	QuestionID Digest      `json:"question_id"`
	AttemptID  Digest      `json:"attempt_id"`
	Answer     ArtifactRef `json:"answer"`
}

func (Rederive) kind() RecordKind         { return KindRederive }
func (r Rederive) dependencies() []Digest { return []Digest{r.QuestionID, r.AttemptID} }
func (r Rederive) validate(meta Meta) error {
	if err := requireRole(meta, RoleRederiver); err != nil {
		return err
	}
	if err := validateReferences(r.dependencies()); err != nil {
		return err
	}
	return r.Answer.Validate()
}

type CheckMethod string

const (
	CheckQuote              CheckMethod = "quote"
	CheckPath               CheckMethod = "path"
	CheckArithmetic         CheckMethod = "arithmetic"
	CheckDate               CheckMethod = "date"
	CheckTest               CheckMethod = "test"
	CheckLean               CheckMethod = "lean"
	CheckBodyPatternAbsence CheckMethod = "body-pattern-absence"
)

type CheckStatus string

const (
	CheckPassed  CheckStatus = "pass"
	CheckFailed  CheckStatus = "fail"
	CheckBlocked CheckStatus = "blocked"
)

type Check struct {
	QuestionID Digest      `json:"question_id"`
	SubjectID  Digest      `json:"subject_id"`
	Method     CheckMethod `json:"method"`
	Status     CheckStatus `json:"status"`
	Evidence   ArtifactRef `json:"evidence"`
}

func (Check) kind() RecordKind { return KindCheck }
func (c Check) dependencies() []Digest {
	if c.SubjectID == c.QuestionID {
		return []Digest{c.QuestionID}
	}
	return []Digest{c.QuestionID, c.SubjectID}
}
func (c Check) validate(meta Meta) error {
	if err := requireRole(meta, RoleMachine); err != nil {
		return err
	}
	switch c.Method {
	case CheckQuote, CheckPath, CheckArithmetic, CheckDate, CheckTest, CheckLean, CheckBodyPatternAbsence:
	default:
		return errors.New("unknown check method")
	}
	switch c.Status {
	case CheckPassed, CheckFailed, CheckBlocked:
	default:
		return errors.New("unknown check status")
	}
	if err := validateReferences(c.dependencies()); err != nil {
		return err
	}
	return c.Evidence.Validate()
}

type Authority string

const (
	AuthorityMachine    Authority = "machine"
	AuthorityCrossModel Authority = "cross-model"
	AuthorityOwner      Authority = "owner"
)

type Verdict struct {
	QuestionID     Digest      `json:"question_id"`
	Basis          []Digest    `json:"basis"`
	Authority      Authority   `json:"authority"`
	Outcome        Outcome     `json:"outcome"`
	Reason         ArtifactRef `json:"reason"`
	JudgeAttemptID Digest      `json:"judge_attempt_id,omitempty"`
	ErrorClass     string      `json:"error_class,omitempty"`
	DetailCode     string      `json:"detail_code,omitempty"`
	ErrorTarget    string      `json:"error_target,omitempty"`
}

func (Verdict) kind() RecordKind { return KindVerdict }
func (v Verdict) dependencies() []Digest {
	refs := append([]Digest{v.QuestionID}, v.Basis...)
	if v.JudgeAttemptID != "" {
		refs = append(refs, v.JudgeAttemptID)
	}
	return refs
}
func (v Verdict) validate(meta Meta) error {
	var role Role
	switch v.Authority {
	case AuthorityMachine:
		role = RoleMachine
	case AuthorityCrossModel:
		role = RoleJudge
	case AuthorityOwner:
		role = RoleOwner
	default:
		return errors.New("unknown verdict authority")
	}
	if err := requireRole(meta, role); err != nil {
		return err
	}
	if !v.Outcome.factual() && v.Outcome != OutcomeUnresolved {
		return errors.New("unknown verdict outcome")
	}
	if len(v.Basis) == 0 {
		return errors.New("verdict requires a nonempty evidence basis")
	}
	if err := validateReferences(v.dependencies()); err != nil {
		return err
	}
	if v.JudgeAttemptID != "" && v.Authority != AuthorityCrossModel {
		return errors.New("judge attempt requires cross-model authority")
	}
	for _, code := range []string{v.ErrorClass, v.DetailCode, v.ErrorTarget} {
		if code != "" && !identifier.MatchString(code) {
			return errors.New("invalid verdict classification code")
		}
	}
	return v.Reason.Validate()
}

type SignatureDecision string

const (
	SignatureAccept  SignatureDecision = "accept"
	SignatureDecline SignatureDecision = "decline"
)

type Signature struct {
	Verdicts    []Digest          `json:"verdicts"`
	Decision    SignatureDecision `json:"decision"`
	Results     ArtifactRef       `json:"results"`
	Report      ArtifactRef       `json:"report"`
	Attestation ArtifactRef       `json:"attestation"`
}

func (Signature) kind() RecordKind         { return KindSignature }
func (s Signature) dependencies() []Digest { return append([]Digest(nil), s.Verdicts...) }
func (s Signature) validate(meta Meta) error {
	if err := requireRole(meta, RoleOwner); err != nil {
		return err
	}
	if s.Decision != SignatureAccept && s.Decision != SignatureDecline {
		return errors.New("invalid signature decision")
	}
	if err := validateReferences(s.Verdicts); err != nil {
		return err
	}
	return validateArtifacts(s.Results, s.Report, s.Attestation)
}

func requireRole(meta Meta, role Role) error {
	if meta.Actor.Role != role {
		return fmt.Errorf("record actor must have role %q", role)
	}
	return nil
}
