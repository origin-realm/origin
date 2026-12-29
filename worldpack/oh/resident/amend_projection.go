package resident

import (
	"context"
	"slices"
	"sort"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

type amendmentVersion struct {
	row              oh.Row
	question, submit oh.Record
	reviews          []oh.Record
	marker           *amendmentOriginal
	prior            *amendmentVersion
	successors       []*amendmentVersion
	adopted          AmendmentRef
	kept             bool
}

func (v *amendmentVersion) root() *amendmentVersion {
	for v.prior != nil {
		v = v.prior
	}
	return v
}

func (v *amendmentVersion) exactUse() oh.Use {
	return oh.Use{Task: v.row.Task, Submission: v.row.Ticket, Tree: v.row.Submission.Tree, CheckInput: v.row.Submission.CheckInput}
}

func (v *amendmentVersion) heads(step int) []*amendmentVersion {
	var heads []*amendmentVersion
	for _, next := range v.successors {
		if next.adopted.VerificationStep <= step {
			heads = append(heads, next.heads(step)...)
		}
	}
	if len(heads) == 0 {
		return []*amendmentVersion{v}
	}
	return heads
}

// Equal-body keeps are version aliases, not new grounds for a recall.
func (v *amendmentVersion) contentVersion() *amendmentVersion {
	for v.kept {
		v = v.prior
	}
	return v
}

type amendmentProjection struct {
	ctx             context.Context
	archive         Archive
	snapshot        oh.Snapshot
	versions        map[string]*amendmentVersion
	ordered         []*amendmentVersion
	refs            map[int]AmendmentRef // verified once per submission/review step
	missingEvidence bool                 // Used only by the strict basis history query.
}

func (a Archive) amendmentProjection(ctx context.Context, s oh.Snapshot) (amendmentProjection, error) {
	p := amendmentProjection{ctx: ctx, archive: a, snapshot: s, versions: make(map[string]*amendmentVersion), refs: make(map[int]AmendmentRef)}
	for _, row := range s.Rows() {
		if row.Question.Material == "" || row.Question.MaterialChecker != "" {
			// Neither Git nor native-checker volumes are part of this workflow.
			return amendmentProjection{ctx: ctx}, ctx.Err()
		}
		if OnlyMaterial(row.Question) {
			v := &amendmentVersion{row: row}
			p.versions[row.Task], p.ordered = v, append(p.ordered, v)
		}
	}
	for _, record := range s.Log {
		if err := ctx.Err(); err != nil {
			return p, err
		}
		v := p.versions[record.Entry.Task]
		if v == nil || record.Rejection != "" {
			continue
		}
		switch {
		case record.Entry.Question != nil:
			v.question = record
		case record.Entry.Submission != nil:
			if v.row.Ticket == rules.SubmissionTicket(record.Step, v.question.Ref, record.Ref) {
				v.submit = record
			}
		case record.Entry.Verification != nil:
			if v.row.Ticket == record.Entry.Verification.Submission {
				v.reviews = append(v.reviews, record)
			}
		}
	}
	err := p.loadAdoptions()
	return p, err
}

func (p *amendmentProjection) loadAdoptions() error {
	type adoption struct {
		version *amendmentVersion
		review  oh.Record
	}
	var adoptions []adoption
	for _, v := range p.ordered {
		if err := p.ctx.Err(); err != nil {
			return err
		}
		q := v.row.Question
		if len(q.Check) != 2 || len(q.Needs) == 0 || len(q.Needs) > 2 || v.question.Step == 0 {
			continue
		}
		// Inspect possible marker originals, not all answer bodies or their
		// chains of historical claims and receipts.
		raw, err := p.archive.Raw(p.ctx, q.Material)
		if err != nil {
			// A passed candidate could be an unobserved competing adoption.
			if v.row.Status == oh.Passed {
				p.missingEvidence = true
			}
			continue
		}
		marker, ok := readAmendmentOriginal(raw, q)
		if !ok {
			continue
		}
		v.marker = &marker
		if v.row.Status != oh.Passed {
			continue
		}
		for _, review := range v.reviews {
			if row, ok := p.snapshot.RowAt(review.Step, v.row.Task); ok && row.Status == oh.Passed && independentAmendmentReview(v, review) {
				adoptions = append(adoptions, adoption{v, review})
				break
			}
		}
	}
	sort.Slice(adoptions, func(i, j int) bool { return adoptions[i].review.Step < adoptions[j].review.Step })
	for _, pick := range adoptions {
		if err := p.ctx.Err(); err != nil {
			return err
		}
		p.adopt(pick.version, pick.review)
	}
	return p.ctx.Err()
}

func ordinaryAmendmentUse(v *amendmentVersion, use oh.Use) bool {
	return v != nil && v.submit.Step != 0 && use == v.exactUse()
}

func independentAmendmentReview(v *amendmentVersion, record oh.Record) bool {
	review := record.Entry.Verification
	if review == nil || !review.Approved || review.After == nil || v.row.Submission == nil {
		return false
	}
	by := claimActor(v.row.Submission.By)
	judge := claimActor(review.By)
	return judge.Name != "" && judge.Family != "" && judge.Name != by.Name && judge.Family != by.Family &&
		strings.ToLower(strings.TrimSpace(review.DecidedBy)) != by.Name
}

func (p *amendmentProjection) ref(v *amendmentVersion, at oh.Record) (AmendmentRef, bool) {
	if cached, exists := p.refs[at.Step]; exists {
		return cached, cached.Task != ""
	}
	p.refs[at.Step] = AmendmentRef{}
	row, ok := p.snapshot.RowAt(at.Step, v.row.Task)
	if !ok || row.Ticket != v.row.Ticket {
		return AmendmentRef{}, false
	}
	detail, err := p.archive.DetailAt(p.ctx, p.snapshot, row, at.Step)
	if err != nil || detail.Submission == nil {
		p.missingEvidence = true
		return AmendmentRef{}, false
	}
	ref := AmendmentRef{Task: row.Task, SubmissionRef: row.Ticket, BodySHA256: detail.Submission.Body,
		OriginalSHA256: detail.OriginalRef, TakeBody: amendmentTakeBody(row.Task, detail.Submission.Body)}
	if at.Entry.Verification != nil {
		ref.VerificationRef, ref.VerificationStep = at.Ref, at.Step
	}
	p.refs[at.Step] = ref
	return ref, true
}

func (p *amendmentProjection) approved(v *amendmentVersion, step int) (AmendmentRef, bool) {
	if v == nil || v.submit.Step == 0 {
		return AmendmentRef{}, false
	}
	row, ok := p.snapshot.RowAt(step, v.row.Task)
	if !ok || row.Status != oh.Passed || row.Ticket != v.row.Ticket {
		return AmendmentRef{}, false
	}
	for i := len(v.reviews) - 1; i >= 0; i-- {
		review := v.reviews[i]
		if review.Step <= step {
			if independentAmendmentReview(v, review) {
				return p.ref(v, review)
			}
			break
		}
	}
	return AmendmentRef{}, false
}

func (p *amendmentProjection) pinned(pin amendmentPin, step int) (*amendmentVersion, AmendmentRef, bool) {
	v := p.versions[pin.Task]
	if v == nil || v.submit.Step == 0 || v.row.Ticket != pin.SubmissionRef {
		return nil, AmendmentRef{}, false
	}
	row, ok := p.snapshot.RowAt(step, v.row.Task)
	if !ok || row.Status != oh.Passed || row.Ticket != v.row.Ticket {
		return nil, AmendmentRef{}, false
	}
	for _, review := range v.reviews {
		if review.Step <= step && review.Ref == pin.VerificationRef && independentAmendmentReview(v, review) {
			ref, ok := p.ref(v, review)
			row, hadReview := p.snapshot.RowAt(review.Step, v.row.Task)
			return v, ref, ok && hadReview && row.Status == oh.Passed && ref.pin() == pin
		}
	}
	return nil, AmendmentRef{}, false
}

func (p *amendmentProjection) adopt(v *amendmentVersion, review oh.Record) {
	target, prior, uses := p.markerBindings(*v.marker, v.question.Step-1)
	if target == nil || target.row.Status != oh.Passed || !slices.Equal(v.submit.Uses, uses) {
		return
	}
	// Replay adoption at the moment of approval, not against today's heads:
	// a conflict that arrived later must not undo an earlier valid adoption.
	if !p.reviewStillCurrent(*v.marker, review.Step-1) {
		return
	}
	result, ok := p.ref(v, review)
	if !ok || checkAmendmentContent(v.marker.Intent, prior.BodySHA256, result.BodySHA256) != nil {
		return
	}
	v.adopted, v.prior, v.kept = result, target, v.marker.Intent == AmendmentKeep
	target.successors = append(target.successors, v)
}

func (p *amendmentProjection) markerBindings(m amendmentOriginal, before int) (*amendmentVersion, AmendmentRef, []oh.Use) {
	target, prior, ok := p.pinned(m.Target, before)
	if !ok {
		return nil, AmendmentRef{}, nil
	}
	uses := []oh.Use{target.exactUse()}
	if m.Basis != nil {
		basis, _, ok := p.pinned(*m.Basis, before)
		if !ok || p.reviewPrevious(target, basis, before) == nil {
			return nil, AmendmentRef{}, nil
		}
		uses = append(uses, basis.exactUse())
	}
	return target, prior, uses
}

func (p *amendmentProjection) reviewStillCurrent(m amendmentOriginal, step int) bool {
	if m.Basis == nil {
		// Explicit corrections may compete; unlike a review, they do not
		// claim to be following the sole effective version of a dependency.
		return true
	}
	_, _, uses := p.markerBindings(m, step)
	return uses != nil
}

type amendmentObservation struct {
	version *amendmentVersion
	step    int
}

// A review's actual use of a new basis supersedes older uses of that source.
// An ordinary correction binds its old version and inherits its obligations.
func (p *amendmentProjection) observations(consumer *amendmentVersion) map[*amendmentVersion][]amendmentObservation {
	out := make(map[*amendmentVersion][]amendmentObservation)
	consumerRoot := consumer.root()
	for cursor := consumer; cursor != nil; cursor = cursor.prior {
		for _, use := range cursor.submit.Uses {
			upstream := p.versions[use.Task]
			if !ordinaryAmendmentUse(upstream, use) {
				continue
			}
			root := upstream.root()
			if root == consumerRoot {
				continue
			}
			seen := out[root]
			if len(seen) == 0 || seen[0].step == cursor.submit.Step {
				out[root] = append(seen, amendmentObservation{upstream, cursor.submit.Step})
			}
		}
	}
	return out
}

func (p *amendmentProjection) reviewPrevious(target, basis *amendmentVersion, step int) *amendmentVersion {
	if target == nil || basis == nil || basis.prior == nil || basis.kept || basis.adopted.VerificationStep > step {
		return nil
	}
	targetHeads := target.root().heads(step)
	basisHeads := basis.root().heads(step)
	if len(targetHeads) != 1 || targetHeads[0] != target || len(basisHeads) != 1 || basisHeads[0].contentVersion() != basis {
		return nil
	}
	for _, observed := range p.observations(target)[basis.root()] {
		old, ok := p.approved(observed.version, observed.step-1)
		if ok && old.BodySHA256 != basis.adopted.BodySHA256 {
			return observed.version
		}
	}
	return nil
}

// Amendments projects material recalls from admitted uses; it makes no writes
// and does not replace tickets, open a review, or alter historical acceptance.
func (a Archive) Amendments(ctx context.Context, s oh.Snapshot) ([]AmendmentNotice, error) {
	if a.objects == nil {
		return nil, ctx.Err()
	}
	p, err := a.amendmentProjection(ctx, s)
	if err != nil {
		return nil, err
	}
	return p.notices(), ctx.Err()
}

func (p *amendmentProjection) notices() []AmendmentNotice {
	if !slices.ContainsFunc(p.ordered, func(v *amendmentVersion) bool { return v.prior != nil }) {
		return nil
	}
	var notices []AmendmentNotice
	step := len(p.snapshot.Log)
	for _, consumer := range p.ordered {
		if p.ctx.Err() != nil {
			return nil
		}
		if len(consumer.successors) > 1 {
			if old, ok := p.approved(consumer, step); ok {
				notices = append(notices, AmendmentNotice{Target: old, Previous: old,
					Conflicts: amendmentRefs(consumer.successors), ConflictOnly: true})
			}
		}
		if consumer.submit.Step == 0 || len(consumer.successors) != 0 || consumer.marker != nil && consumer.prior == nil {
			continue
		}
		if len(consumer.root().heads(step)) != 1 {
			continue
		}
		for root, observations := range p.observations(consumer) {
			if len(root.successors) == 0 {
				continue
			}
			if notice, ok := p.notice(consumer, root.heads(step), observations); ok {
				notices = append(notices, notice)
			}
		}
	}
	sort.Slice(notices, func(i, j int) bool {
		x, y := notices[i], notices[j]
		if x.Target.Task != y.Target.Task {
			return x.Target.Task < y.Target.Task
		}
		return x.Previous.Task < y.Previous.Task
	})
	return notices
}

func amendmentRefs(versions []*amendmentVersion) []AmendmentRef {
	refs := make([]AmendmentRef, 0, len(versions))
	for _, v := range versions {
		refs = append(refs, v.adopted)
	}
	return refs
}

func compareAmendmentHeads(previous AmendmentRef, heads []*amendmentVersion) (AmendmentRef, bool) {
	if len(heads) == 1 {
		basis := heads[0].contentVersion().adopted
		return basis, basis.Task != "" && basis.BodySHA256 != previous.BodySHA256
	}
	return AmendmentRef{}, slices.ContainsFunc(heads, func(v *amendmentVersion) bool {
		return v.adopted.BodySHA256 != previous.BodySHA256
	})
}

func (p *amendmentProjection) notice(consumer *amendmentVersion, heads []*amendmentVersion, observations []amendmentObservation) (AmendmentNotice, bool) {
	for _, observation := range observations {
		previous, ok := p.approved(observation.version, observation.step-1)
		if !ok {
			continue
		}
		basis, changed := compareAmendmentHeads(previous, heads)
		if !changed {
			// Equal-byte branches do not recall a consumer's content. The
			// separate conflict still identifies the competing tickets.
			continue
		}
		at := consumer.submit
		if len(consumer.reviews) != 0 {
			at = consumer.reviews[len(consumer.reviews)-1]
		}
		target, ok := p.ref(consumer, at)
		if !ok {
			return AmendmentNotice{}, false
		}
		notice := AmendmentNotice{Target: target, Previous: previous, Basis: basis}
		if len(heads) > 1 {
			notice.Conflicts = amendmentRefs(heads)
		} else {
			notice.Reviews = p.pendingReviews(consumer, heads[0].contentVersion())
		}
		return notice, true
	}
	return AmendmentNotice{}, false
}

// ClaimBasisNotice distinguishes the basis in a live claim packet from newer
// accepted material variants. It never substitutes a new basis into that packet.
type ClaimBasisNotice struct {
	Bound     AmendmentRef
	NewBasis  AmendmentRef
	Conflicts []AmendmentRef
}

// ClaimBasisNotices is read-only. detail is the verified detail for a live
// claim on s. An unfiled re-claim may be considered, but a previously admitted
// submission or a structured amendment remains in the original workflow.
func (a Archive) ClaimBasisNotices(ctx context.Context, s oh.Snapshot, detail Detail) ([]ClaimBasisNotice, error) {
	if _, continued := s.Continuation(); continued || s.HistoricalRefusal() != "" ||
		detail.Packet == nil || len(detail.Packet.Upstream) == 0 {
		return nil, nil
	}
	current, ok := s.RowAt(len(s.Log), detail.Task.Task)
	if !ok || current.Claim == nil || current.ClaimRef == "" || current.ClaimRef != detail.Task.ClaimRef ||
		!OnlyMaterial(current.Question) || current.Question.Material == "" || current.Question.MaterialChecker != "" ||
		current.Question.Material != detail.OriginalRef {
		return nil, nil
	}
	claimStep := 0
	for _, record := range s.Log {
		if record.Entry.Task != current.Task || record.Rejection != "" {
			continue
		}
		if record.Entry.Submission != nil {
			return nil, nil
		}
		if record.Entry.Claim != nil && *record.Entry.Claim == *current.Claim && rules.Ticket(record.Step, record.Ref) == current.ClaimRef {
			claimStep = record.Step
		}
	}
	if claimStep == 0 {
		return nil, nil
	}
	p, err := a.amendmentProjection(ctx, s)
	if err != nil {
		return nil, err
	}
	consumer := p.versions[current.Task]
	if consumer == nil || consumer.submit.Step != 0 || consumer.marker != nil || consumer.question.Ref != detail.QuestionRef {
		return nil, nil
	}
	packet, err := a.packet(ctx, detail, current.Claim.Packet)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(packet.Upstream, detail.Packet.Upstream) {
		return nil, nil
	}
	var notices []ClaimBasisNotice
	step := len(s.Log)
	for _, use := range packet.Upstream {
		version := p.versions[use.Task]
		if !ordinaryAmendmentUse(version, use) {
			continue
		}
		root := version.root()
		if len(root.successors) == 0 {
			continue
		}
		heads := root.heads(step)
		bound, ok := p.approved(version, claimStep-1)
		if !ok {
			continue
		}
		if len(heads) > 1 {
			notices = append(notices, ClaimBasisNotice{Bound: bound, Conflicts: amendmentRefs(heads)})
		} else if basis, changed := compareAmendmentHeads(bound, heads); changed {
			notices = append(notices, ClaimBasisNotice{Bound: bound, NewBasis: basis})
		}
	}
	return notices, ctx.Err()
}

func (p *amendmentProjection) pendingReviews(target, basis *amendmentVersion) []AmendmentReview {
	var out []AmendmentReview
	for _, v := range p.ordered {
		if v.marker == nil || v.marker.Basis == nil || v.marker.Target.Task != target.row.Task ||
			v.marker.Basis.Task != basis.row.Task || v.row.Status == oh.Passed {
			continue
		}
		_, _, uses := p.markerBindings(*v.marker, v.question.Step-1)
		if uses == nil || v.submit.Step != 0 && !slices.Equal(v.submit.Uses, uses) {
			continue
		}
		out = append(out, AmendmentReview{Task: v.row.Task, Intent: v.marker.Intent, Status: v.row.Status})
	}
	return out
}
