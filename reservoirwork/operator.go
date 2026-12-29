package reservoirwork

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/nous/resident/supervision"
)

const OperatorSchema = "origin.reservoirwork-operator/1"

// Operation describes one custody interval. Access is a local operator
// attestation, not an authentication mechanism or a resident permission.
type Operation struct {
	Mode        string
	Directory   string
	Cut         *supervision.OperatorCut
	Request     *supervision.GrantRequest
	GrantID     string
	FixturePlan string
	Access      supervision.OperatorAccess
}

type Recovery struct {
	Kind   string                  `json:"kind"`
	Before supervision.OperatorCut `json:"before"`
	After  supervision.OperatorCut `json:"after"`
}

type OperatorReport struct {
	Mode       string                        `json:"mode"`
	Identity   *supervision.OperatorIdentity `json:"identity,omitempty"`
	Cut        *supervision.OperatorCut      `json:"cut,omitempty"`
	Status     *supervision.OperatorStatus   `json:"status,omitempty"`
	Progress   *supervision.OperatorProgress `json:"progress,omitempty"`
	Receipt    *supervision.GrantReceipt     `json:"receipt,omitempty"`
	Inspection *supervision.Inspection       `json:"inspection,omitempty"`
}

type Report struct {
	Schema          string          `json:"schema"`
	Profile         string          `json:"profile"`
	Operator        *OperatorReport `json:"operator"`
	Goal            Goal            `json:"goal"`
	Recovery        *Recovery       `json:"recovery,omitempty"`
	ProviderEntries int             `json:"provider_entries"`
	PrivateEntries  []Entry         `json:"private_provider_entries,omitempty"`
	Error           string          `json:"error,omitempty"`
}

func (o Operation) validate() error {
	if !filepath.IsAbs(o.Directory) {
		return errors.New("reservoirwork: installation directory must be absolute")
	}
	if o.Access.IncludePrivate && !o.Access.TrustedOperator {
		return errors.New("reservoirwork: private evidence requires trusted operator attestation")
	}
	if o.Mode != "inspect" && !o.Access.TrustedOperator {
		return errors.New("reservoirwork: effect decisions require trusted operator attestation")
	}
	switch o.Mode {
	case "create", "inspect":
		if o.Cut != nil || o.Request != nil || o.GrantID != "" {
			return errors.New("reservoirwork: create and inspect take no cut, request or grant ID")
		}
	case "submit":
		if o.Cut == nil || o.Request == nil || o.GrantID != "" {
			return errors.New("reservoirwork: submit requires a retained cut and authored request, not a grant ID")
		}
	case "continue":
		if o.Cut == nil || o.Request != nil {
			return errors.New("reservoirwork: continue requires a retained cut and no request")
		}
	default:
		return fmt.Errorf("reservoirwork: unknown operation %q", o.Mode)
	}
	if o.FixturePlan != "" && o.Mode != "create" && !(o.Mode == "continue" && o.GrantID == "") {
		return errors.New("reservoirwork: fixture plan is only for initial content work")
	}
	if o.FixturePlan != "" {
		_, _, err := Providers(o.FixturePlan)
		return err
	}
	return nil
}

// Run executes an operation against the fixed reservoir world. An untrusted
// inspect returns only unavailability; it does not examine the installation.
// Effect operations close custody before freshly verifying the returned cut.
func (binding *Binding) Run(ctx context.Context, o Operation) (result *Report, err error) {
	if ctx == nil {
		return nil, errors.New("reservoirwork: context is required")
	}
	if err := o.validate(); err != nil {
		return nil, err
	}
	result = &Report{
		Schema:   OperatorSchema,
		Profile:  "reservoirwork",
		Operator: &OperatorReport{Mode: o.Mode},
		Goal:     Unavailable("no verified current goal cut"),
	}
	defer func() {
		if err != nil {
			result.Error = err.Error()
		}
	}()
	if !o.Access.TrustedOperator {
		result.Goal = Unavailable("trusted operator attestation is required for private goal evidence")
		return result, nil
	}
	identity := binding.operator.Identity()
	result.Operator.Identity = &identity
	if o.Mode == "inspect" {
		goal, view, inspectErr := binding.capture(ctx, o.Directory)
		result.Goal = goal
		result.Operator.Cut = goal.Cut
		if !o.Access.IncludePrivate {
			redactInspection(&view)
		}
		result.Operator.Inspection = &view
		return result, inspectErr
	}

	var prior supervision.Inspection
	var session *supervision.OperatorSession
	if o.Mode == "create" {
		session, err = binding.operator.Create(ctx, o.Directory)
	} else {
		result.Goal, prior, err = binding.capture(ctx, o.Directory)
		if o.Access.IncludePrivate {
			result.Operator.Inspection = &prior
		}
		if err != nil {
			return result, err
		}
		actual := Cut(prior)
		result.Operator.Cut = &actual
		if *o.Cut != actual {
			return result, errors.New("reservoirwork: caller cut differs from fresh complete inspection")
		}
		session, err = binding.operator.Resume(ctx, o.Directory, *o.Cut)
	}
	if err != nil {
		result.Goal = Unavailable("custody/open failed; no returned operation cut")
		result.Operator.Cut = nil
		return result, err
	}
	defer func() {
		err = errors.Join(err, binding.finish(ctx, o, session, result))
	}()

	status, err := session.Status()
	if err != nil {
		return result, err
	}
	if o.Cut != nil && status.Cut != *o.Cut {
		// Resume can legitimately recover a cut without invoking Advance.
		result.Recovery = &Recovery{Kind: "resume-changed-cut; no advance invoked", Before: *o.Cut, After: status.Cut}
		return result, nil
	}
	switch o.Mode {
	case "create":
		envelope, err := ServiceEnvelope()
		if err != nil {
			return result, err
		}
		if _, err := session.EnableServices(ctx, envelope, nil); err != nil {
			return result, err
		}
	case "submit":
		receipt, err := binding.submit(ctx, session, prior, result.Goal, *o.Request)
		if err == nil {
			result.Operator.Receipt = &receipt
		}
		return result, err
	case "continue":
		if err := allowReservoirContinuation(prior, status, result.Goal, o.GrantID); err != nil {
			return result, err
		}
	}

	plan := o.FixturePlan
	if o.GrantID == "" && plan == "" {
		plan = "fill-first"
	}
	providers, entries, err := Providers(plan)
	if err != nil {
		return result, err
	}
	progress, err := session.Advance(ctx, 1, providers)
	result.Operator.Progress = &progress
	observed := entries()
	result.ProviderEntries = len(observed)
	if o.Access.IncludePrivate {
		result.PrivateEntries = observed
	}
	if err == nil && (progress.Completed != 1 || !progress.Replayed || progress.Before == progress.After) {
		err = errors.New("reservoirwork: advance did not verify one completed phase at a changed cut")
	}
	return result, err
}

// Prepare checks a caller-retained cut against a fresh, read-only inspection
// and authors a request for one phase. It does not acquire an effect session,
// reserve provider entries or grant work. A later submit must recheck the cut.
func (binding *Binding) Prepare(ctx context.Context, directory string, cut supervision.OperatorCut, requestID string, access supervision.OperatorAccess) (supervision.GrantRequest, error) {
	if !access.TrustedOperator {
		return supervision.GrantRequest{}, errors.New("reservoirwork: preparing a request requires trusted operator attestation")
	}
	if ctx == nil || !filepath.IsAbs(directory) {
		return supervision.GrantRequest{}, errors.New("reservoirwork: context and absolute installation directory are required")
	}
	if strings.TrimSpace(requestID) == "" || len(requestID) > 128 || !utf8.ValidString(requestID) {
		return supervision.GrantRequest{}, errors.New("reservoirwork: request ID must be nonblank UTF-8 of at most 128 bytes")
	}
	view, err := binding.operator.ObserveSnapshot(ctx, directory, supervision.OperatorAccess{
		TrustedOperator: true,
		IncludePrivate:  true,
	}, nil)
	if err != nil {
		return supervision.GrantRequest{}, err
	}
	goal, err := binding.project(view)
	if err != nil {
		return supervision.GrantRequest{}, err
	}
	if Cut(view) != cut {
		return supervision.GrantRequest{}, errors.New("reservoirwork: caller cut differs from fresh complete inspection")
	}
	if err := allowFreshReservoir(goal); err != nil {
		return supervision.GrantRequest{}, err
	}
	state := view.Private.State
	if !view.RecordedPhasesDone || state.Correction != nil {
		return supervision.GrantRequest{}, errors.New("reservoirwork: finish the initial content, pending phase or correction before preparing new work")
	}
	if view.Work != nil && !view.Work.CurrentGrantDone {
		return supervision.GrantRequest{}, errors.New("reservoirwork: the current grant still has work; continue it before preparing a new request")
	}
	if state.WorkAuthority != nil {
		for _, grant := range state.WorkAuthority.Grants {
			if grant.Request.RequestID == requestID {
				return supervision.GrantRequest{}, errors.New("reservoirwork: request ID already used; keep the original JSON for any exact retry")
			}
		}
	}
	return binding.Request(requestID, cut), nil
}

func (binding *Binding) submit(ctx context.Context, session *supervision.OperatorSession, prior supervision.Inspection, goal Goal, request supervision.GrantRequest) (supervision.GrantReceipt, error) {
	// The supervisor handles exact request recovery. Check this before
	// applying fresh-work feasibility, without changing the original bytes.
	if authority := prior.Private.State.WorkAuthority; authority != nil {
		for _, grant := range authority.Grants {
			if grant.Request.RequestID == request.RequestID {
				return session.GrantWork(ctx, request)
			}
		}
	}
	if err := binding.ValidateRequest(request); err != nil {
		return supervision.GrantReceipt{}, err
	}
	if err := allowFreshReservoir(goal); err != nil {
		return supervision.GrantReceipt{}, err
	}
	if goal.InFlight {
		return supervision.GrantReceipt{}, errors.New("reservoirwork: complete the frozen phase before requesting more work")
	}
	return session.GrantWork(ctx, request)
}

func (binding *Binding) finish(ctx context.Context, o Operation, session *supervision.OperatorSession, result *Report) error {
	status, statusErr := session.Status()
	if statusErr == nil {
		result.Operator.Status = &status
		result.Operator.Cut = &status.Cut
		if !o.Access.IncludePrivate && status.Services != nil {
			for i := range status.Services.Entries {
				status.Services.Entries[i].Result = nil
			}
		}
	} else {
		result.Operator.Cut = nil
	}
	closeErr := session.Close()
	goal, view, goalErr := binding.capture(context.WithoutCancel(ctx), o.Directory)
	if o.Access.IncludePrivate {
		result.Operator.Inspection = &view
	}
	progress := result.Operator.Progress
	cutMatches := result.Operator.Cut != nil && goal.Cut != nil && *result.Operator.Cut == *goal.Cut
	if progress != nil {
		cutMatches = cutMatches && progress.After == status.Cut && (o.Cut == nil || progress.Before == *o.Cut)
	}
	if goalErr != nil || !cutMatches {
		result.Goal = Unavailable("post-close goal is unavailable or differs from the returned operation cut")
		if goalErr == nil {
			goalErr = errors.New("reservoirwork: post-close cut mismatch")
		}
	} else {
		result.Goal = goal
	}
	return errors.Join(statusErr, closeErr, goalErr)
}

func redactInspection(view *supervision.Inspection) {
	view.Private = nil
	if view.Services != nil {
		for i := range view.Services.Entries {
			view.Services.Entries[i].Result = nil
		}
	}
}
func allowFreshReservoir(goal Goal) error {
	if goal.State == "unavailable" {
		return errors.New("reservoirwork: fresh work requires a verified goal cut")
	}
	if goal.State == "complete" {
		return errors.New("reservoirwork: fixed goal is complete; fresh work refused")
	}
	if !goal.InFlight && (goal.FreshWorkFeasible == nil || !*goal.FreshWorkFeasible) {
		return errors.New("reservoirwork: fixed goal is infeasible within the remaining finite envelope")
	}
	return nil
}

func allowReservoirContinuation(view supervision.Inspection, status supervision.OperatorStatus, goal Goal, named string) error {
	if view.Private == nil || status.Cut != Cut(view) || status.Services == nil || status.Services.Revoked || status.Services.Pending != 0 {
		return errors.New("reservoirwork: continuation lacks a matching healthy service cut")
	}
	state := view.Private.State
	var pending *supervision.PhaseRecord
	if len(state.Phases) > 0 && state.Phases[len(state.Phases)-1].Status != supervision.PhaseComplete {
		pending = &state.Phases[len(state.Phases)-1]
	}
	if pending != nil {
		if pending.Hold != nil || pending.Status == supervision.PhaseHeld || pending.Completion != nil {
			return errors.New("reservoirwork: pending effect/memory liability is not a callable phase")
		}
		if len(pending.Plan.Requests) != len(state.Config.Residents) || len(pending.Attempts) > len(pending.Plan.Requests) {
			return errors.New("reservoirwork: frozen roster is incomplete")
		}
		for _, attempt := range pending.Attempts {
			switch attempt.Phase {
			case resident.PhasePrepared, resident.PhaseProposed, resident.PhaseSubmissionStarted, resident.PhaseSubmitted:
			default:
				return errors.New("reservoirwork: uncertain attempt cannot be recalled")
			}
		}
	}
	if named == "" {
		// Only the first configured content phase, before WorkAuthority, may be
		// grantless. No service-less processing lane and no later free phase.
		if state.WorkAuthority != nil || status.CompletedPhases != 0 || len(state.Phases) > 1 || pending != nil && (pending.Plan.PhaseID != ContentPhase || pending.Plan.GrantID != "") {
			return errors.New("reservoirwork: grantless continuation is confined to initial content")
		}
		for _, member := range state.Config.Residents {
			if member.Content == nil || member.ContentPhase != ContentPhase {
				return errors.New("reservoirwork: no configured initial content phase")
			}
		}
		return nil
	}
	if status.Work == nil || len(status.Work.Grants) == 0 || state.WorkAuthority == nil {
		return errors.New("reservoirwork: no explicit work grant")
	}
	current := status.Work.Grants[len(status.Work.Grants)-1]
	grant := state.WorkAuthority.Grants[len(state.WorkAuthority.Grants)-1]
	if current.GrantID != named || grant.GrantID != named || grant.Request.PhaseAllowance != 1 || status.Work.CurrentGrantDone {
		return fmt.Errorf("reservoirwork: named grant %q is not the current unfinished one-phase grant", named)
	}
	if pending != nil {
		if pending.Plan.GrantID != named || pending.Plan.GrantDigest != grant.GrantDigest || pending.Plan.GrantPhase != 1 || current.BoundPhases != 1 || current.CompletedPhases != 0 {
			return errors.New("reservoirwork: pending phase does not match the exact frozen grant")
		}
		for _, request := range pending.Plan.Requests {
			if request.Content != nil {
				return errors.New("reservoirwork: granted content phase refused")
			}
		}
		// ConfiguredRemaining already includes this incomplete bound phase.
		// The core protects any prepared new entries; known proposals need none.
		return nil
	}
	if current.BoundPhases != 0 || current.RemainingPhases != 1 || current.Disposition != "granted" || status.ConfiguredRemaining < 1 {
		return errors.New("reservoirwork: grant has no new phase capacity")
	}
	return allowFreshReservoir(goal)
}
