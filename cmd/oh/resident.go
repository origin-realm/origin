package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/cmd/oh/precedent"
	"github.com/origin-realm/origin/lab00/counter"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/resident/countercheck"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

const (
	residentDraftFileGuide       = "Save the body in your working directory outside the volume. Pass the file path, not the text, to --body. Do not put drafts inside the ledger or its internal material directories."
	residentDraftPreviewBoundary = " Preflight only: nothing is archived, submitted, or approved."
)

func residentRead(args []string) bool {
	return len(args) == 0 || slices.Contains([]string{"handoff", "pending-review", "extract", "reference", "preflight", "next"}, args[0])
}

type residentOptions struct {
	extract                                                     residentMaterialExtractFlags
	upstreamPosition                                            string
	id, words, original, body, stdout, out, kind, reason, model string
	claim, ticket, ref, contract, next, pick                    string
	originalSHA256                                              oh.Ref
	amend, reconsider, basis, disposition                       string
	verdictAnchor                                               string
	basisHistory                                                *string
	findPassed                                                  *string
	native                                                      string
	by                                                          oh.Actor
	needs, scope                                                []string
	evidence                                                    []string
	exit, bodyPiece                                             int
	approve, reject                                             bool
	shareDraft                                                  bool
	shift                                                       bool
	diff                                                        bool
	precedents                                                  bool
	short                                                       bool
	originalMentions                                            bool
	reported                                                    bool
	matchInputs                                                 bool
	pageNotes                                                   bool
	pageNotesAnchor                                             oh.Ref
}

func residentRequiresActor(action string) bool {
	return slices.Contains([]string{"claim", "submit", "review", "return", "next"}, action)
}

func registerResidentFlags(f *flag.FlagSet, action string, materialOnly bool, o *residentOptions, ticketCount *int) error {
	if action != "next" {
		f.StringVar(&o.id, "id", "", "Task ID")
	}
	if residentRequiresActor(action) {
		f.StringVar(&o.by.Name, "by", "", "Your declared seat name")
		f.StringVar(&o.by.Family, "family", "", "Your declared model family")
	}
	if action == "submit" || action == "return" {
		f.StringVar(&o.claim, "claim", "", "Current claim ticket")
	}
	if action == "review" || action == "return" {
		f.StringVar(&o.reason, "reason", "", "Verdict or reason for returning the claim")
	}
	if materialOnly && (action == "handoff" || action == "pending-review") {
		f.BoolVar(&o.diff, "diff", false, "When work has been resubmitted, show whether the body is unchanged, where it changed, and the previous verdict. Use --diff to see the original text of the changes between the two versions (long passages are excerpted). Each verdict applies to its own submission; changes alone do not establish approval.")
	}
	if materialOnly && (action == "claim" || action == "handoff") {
		registerResidentShortView(f, &o.short)
	}
	if materialOnly && (action == "next" || action == "claim") {
		registerResidentOriginalSHA256(f, &o.originalSHA256)
	}
	if action == "question" || action == "review" {
		f.StringVar(&o.contract, "contract", "", "External verification only: counter.check/v1 or counter.relay/v1. During review, specify a contract only if the task does not already fix one")
	}
	setReadTicket := func(ticket string) error {
		(*ticketCount)++
		o.ticket = ticket
		return nil
	}
	switch action {
	case "question":
		wordsHelp := "Original task wording; defaults to the task ID if left blank"
		if materialOnly {
			wordsHelp = "Original task wording; required for material tasks and cannot be empty or whitespace only"
		}
		f.StringVar(&o.words, "words", "", wordsHelp)
		f.StringVar(&o.original, "original", "", "Ordinary material may use nonempty UTF-8 text, including Markdown. A fixed external contract or native verifier requires a single JSON object. For counter-problem/v1 and counter-prefix/v1, provide only the problem, not the answer")
		if materialOnly {
			f.StringVar(&o.amend, "amend", "", "Previously approved task ID. Use --words for the requested amendment and optionally --original for a requirements file")
			f.StringVar(&o.reconsider, "re-review", "", "Affected task ID. Combine with --basis, --disposition, and --words; do not use --original")
			f.StringVar(&o.basis, "basis", "", "Only with --re-review: ID of an approved amendment task in this ledger")
			f.StringVar(&o.disposition, "disposition", "", "Only with --re-review: change or keep; keep requires the exact bytes of the previous body")
		}
		f.StringVar(&o.native, "native", "", "Full versioned name of the material task's fixed native verifier")
		f.Func("needs", "Prerequisite task ID; repeatable", func(v string) error {
			o.needs = append(o.needs, v)
			return nil
		})
		f.Func("scope", "Git paths to track; repeatable. By default, only the material and prerequisites are tracked", func(v string) error {
			o.scope = append(o.scope, v)
			return nil
		})
	case "claim":
		f.StringVar(&o.model, "model", "", "Required with --id, --pick, or --next: declare your actual model version")
		f.StringVar(&o.next, "next", "", "Claim the first item using its full ledger head digest, only if resident next returns nextClaim. Do not combine with --id or --pick")
		f.StringVar(&o.pick, "pick", "", "Claim only the selection ticket you chose from availableClaims in resident next. Do not combine with --id or --next")
	case "submit":
		f.StringVar(&o.body, "body", "", "Path to the UTF-8 submission body file. "+residentDraftFileGuide)
		if materialOnly {
			f.Func("evidence", "Ordinary manual material tasks: provide a short ASCII label=absolute-local-file-path. Repeat this flag as needed. Evidence is visible to readers of the complete ledger. Example: --evidence 'proof-1=/absolute/path/to/file'", func(value string) error {
				o.evidence = append(o.evidence, value)
				return nil
			})
		}
	case "preflight":
		if !materialOnly {
			return errors.New("preflight requires an original task and explicit --ledger <volume> --material")
		}
		f.StringVar(&o.body, "body", "", "Path to the local candidate certificate. "+residentDraftFileGuide+residentDraftPreviewBoundary)
	case "review":
		f.StringVar(&o.ticket, "submission", "", "Submission reference from the pending-review packet")
		f.StringVar(&o.stdout, "stdout", "", "External verification only: path to the independent verifier's original stdout file. Provide exactly one UTF-8 JSON object without a BOM, not an array. Required for approval and rejection")
		f.IntVar(&o.exit, "exit", -1, "External verification only: the verifier's actual exit code. Required for approval and rejection; only 0 can establish a pass")
		if materialOnly {
			f.BoolVar(&o.matchInputs, residentInputMatchFlag, false, "Standalone ordinary material tasks without a fixed external contract only. Before approval, check the original stdout's task ID, full submission reference, and SHA256 of the actual original and body. Independent reviewers can still reject")
		}
		f.BoolVar(&o.approve, "approve", false, "Explicitly approve as reviewer; mutually exclusive with --reject")
		f.BoolVar(&o.reject, "reject", false, "Reject as reviewer without treating lack of proof as disproof")
	case "extract":
		f.StringVar(&o.out, "out", "", "Save the exact bytes to the specified new file")
		f.StringVar(&o.kind, "kind", "original", "original | body | stdout | receipt | draft (current claimant only) | parent-body (verified parent prerequisite body for a continuation)")
		f.StringVar(&o.ref, "ref", "", "Fingerprint of historical material for this task. To extract the body, give its fingerprint, not the submission reference")
		registerResidentBodyPieceFlag(f, &o.bodyPiece)
		f.StringVar(&o.by.Name, "by", "", "For draft only: public seat name of the current claimant")
		f.StringVar(&o.by.Family, "family", "", "For draft only: family of the current claimant")
		f.StringVar(&o.claim, "claim", "", "For draft only: new claim ticket of the current claimant")
		f.Func("submission", "Save the pending body from a material ledger by current submission reference. Use only with --kind body; not with --ref", setReadTicket)
	case "return":
		f.BoolVar(&o.shareDraft, "share-draft", false, "Explicitly leave the next claimant of this task a draft that failed native preflight")
		f.StringVar(&o.body, "body", "", "Only with --share-draft: file path of a draft outside the volume, not the text itself")
		f.BoolVar(&o.shift, "handoff", false, "Ordinary material only: return your own unsubmitted claim. Checks only that the task can still be claimed in this ledger, not that anyone will take it. "+residentShiftSendGuide)
	case "handoff":
		f.BoolVar(&o.precedents, "precedents", false, "Show verifiable method precedents in this ledger, read-only. Does not add them to the claim packet or task prompt")
		if materialOnly {
			f.BoolFunc("page-notes", "Read exact quotations and notes on an authorized original task page. Use only with --id. Use --page-notes=<page-anchor> to verify the same page and ledger", o.selectPageNotes)
			f.StringVar(&o.verdictAnchor, "original-verdict", "", "Read the original verdict in a standalone local material ledger using the task and review-step:digest-prefix. Does not grant access")
			f.StringVar(&o.by.Name, "by", "", "Search for your unfinished work by public seat name, read-only. Does not authenticate identity. If authorized to search every task original in the ledger, also use --mentions-from originals")
			f.StringVar(&o.by.Family, "family", "", "Disambiguate matching seat names by exact registered family. Does not grant permission")
			registerResidentMentions(f, &o.originalMentions)
			registerResidentBasisHistory(f, &o.basisHistory)
			f.Func("find-passed", "Search currently approved bodies for an exact substring, only if authorized to search all currently approved responses in this standalone local ordinary material ledger. Do not combine with other handoff options", func(value string) error {
				if o.findPassed != nil {
					return errResidentFindPassedUsage
				}
				o.findPassed = &value
				return nil
			})
		}
	case "next":
		f.StringVar(&o.model, "model", "", "Optional when browsing. Declare your actual model version to generate a ready-to-use claim command")
	case "pending-review":
		if materialOnly {
			f.Func("submission", "Read only the specified pending submission. If it changed or is no longer pending, no other submission is opened", setReadTicket)
		}
	default:
		return errors.New("Usage: oh resident [handoff|next|question|note|notes|keep|original|claim|submit|preflight|pending-review|review|return|extract|reference|once|continue]. Omit the action to see handoff options")
	}
	return nil
}

func (cmd command) resident(ctx context.Context, globals, args []string, diagnostic io.Writer) error {
	if len(args) > 0 && args[0] == "continue" {
		return cmd.residentContinue(ctx, args[1:], diagnostic)
	}
	amendment := len(args) > 1 && args[0] == "question" && slices.ContainsFunc(args[1:], residentAmendmentFlag)
	if amendment && !cmd.materialOnly {
		return errors.New("--amend, --re-review, --basis, and --disposition are only for --material resident question")
	}
	if len(args) > 0 && args[0] == "once" {
		if !cmd.materialOnly {
			return errors.New("The one-shot resident requires oh --ledger <dedicated-volume> --material resident once")
		}
		return cmd.residentOnce(ctx, args[1:], diagnostic)
	}
	action := "handoff"
	explicitAction := len(args) > 0
	if explicitAction {
		action, args = args[0], args[1:]
	}
	if action == "note" {
		return cmd.residentPageNote(ctx, args)
	}
	if action == "reference" {
		return cmd.residentReference(ctx, args, diagnostic)
	}
	// The selected write action is still in its parameter checks. None of
	// the following validation opens an archive or calls a write operation.
	cmd.writeReceipt.set(materialWriteNotStarted)
	f := flag.NewFlagSet("resident "+action, flag.ContinueOnError)
	f.SetOutput(diagnostic)
	evidenceRequested := action == "submit" && slices.ContainsFunc(args, submissionEvidenceOption)
	bodyPieceRequested := action == "extract" && slices.ContainsFunc(args, isResidentBodyPieceFlag)
	if evidenceRequested || action == "handoff" || bodyPieceRequested {
		f.SetOutput(io.Discard) // Parse diagnostics can quote pasted material, even before its option is parsed.
	}
	var o residentOptions
	ticketCount := 0
	if err := registerResidentFlags(f, action, cmd.materialOnly, &o, &ticketCount); err != nil {
		return err
	}
	if action == "extract" && cmd.materialOnly && cmd.parentDir == "" {
		registerResidentMaterialExtractFlags(f, &o.extract)
		f.StringVar(&o.upstreamPosition, "prerequisite", "", "Use the prerequisite's short selector from the current active claim in this ledger. Requires --out with a new absolute path outside the volume")
	}
	if amendment || action == "next" || (action == "claim" && slices.ContainsFunc(args, residentClaimSelectionFlag)) {
		if err := validateResidentPickFlags(f, args); err != nil {
			return err
		}
	}
	if action == "return" {
		if err := validateResidentReturnFlags(f, args, cmd.materialOnly); err != nil {
			return err
		}
	}
	parseArgs := args
	if !residentRead([]string{action}) {
		stop, err := scanResidentWriteValues(f, args)
		if err != nil {
			return err
		}
		if stop < len(args) && misplacedMaterialWriteReceiptOption(f.Name(), args[stop]) {
			// Let the real parser handle the prefix first, retaining any
			// earlier help or invalid value instead of guessing the error.
			parseArgs = args[:stop]
		}
	}
	if err := parse(f, parseArgs); err != nil {
		if action == "handoff" {
			if o.basisHistory != nil {
				return errResidentBasisHistoryUsage
			}
			if o.findPassed != nil {
				return errResidentFindPassedUsage
			}
			if err == flag.ErrHelp {
				f.SetOutput(diagnostic)
				f.Usage()
				return err
			}
			return errors.New("Invalid handoff arguments. Run resident handoff --help to check the options")
		}
		if evidenceRequested {
			return errEvidenceFlags
		}
		if bodyPieceRequested {
			if err == flag.ErrHelp {
				f.SetOutput(diagnostic)
				f.Usage()
				return err
			}
			return errResidentBodyPieceUsage
		}
		return err
	}
	if len(parseArgs) != len(args) {
		// This is the actual unknown option; keep FlagSet's original error.
		return misplacedMaterialWriteReceipt(parse(f, args[len(parseArgs):]))
	}
	if bodyPieceRequested {
		if err := validateResidentBodyPieceFlags(f, args, o); err != nil {
			return err
		}
	}
	if o.basisHistory != nil {
		return cmd.residentBasisHistory(ctx, f, args, o.id, oh.Ref(*o.basisHistory))
	}
	if o.pageNotes && !validResidentPageNotesRequest(globals, args, f, o.id) {
		return errResidentPageNotesUsage
	}
	if o.findPassed != nil {
		if f.NFlag() != 1 || !resident.ValidPassedBodyQuery(*o.findPassed) {
			return errResidentFindPassedUsage
		}
		return cmd.residentFindPassed(ctx, *o.findPassed)
	}
	if o.originalMentions {
		if validateResidentPickFlags(f, args) != nil {
			return errResidentMentionsUsage
		}
		if o.id != "" {
			if f.NFlag() != 2 || o.by.Name != "" || o.by.Family != "" {
				return errResidentMentionsUsage
			}
			return cmd.residentOriginalMentions(ctx, oh.Actor{}, o.id)
		}
		expectedFlags := 2
		if o.by.Family != "" {
			expectedFlags++
		}
		if strings.TrimSpace(o.by.Name) == "" || f.NFlag() != expectedFlags {
			return errResidentMentionsUsage
		}
		return cmd.residentOriginalMentions(ctx, o.by, "")
	}
	var materialExtract *residentMaterialExtractSelection
	var upstreamTake *residentUpstreamSelection
	if action == "extract" && cmd.materialOnly {
		var err error
		upstreamTake, err = prepareResidentUpstreamTake(f, args, o.upstreamPosition, o.out)
		if err != nil {
			return err
		}
		materialExtract, err = cmd.prepareResidentMaterialExtract(f, args, o)
		if err != nil {
			return err
		}
	}
	bySelector, hasID, hasBody, hasRef, hasTakeSeat := false, false, false, false, false
	hasVerdictAnchor := false
	f.Visit(func(flag *flag.Flag) {
		hasID = hasID || flag.Name == "id"
		hasVerdictAnchor = hasVerdictAnchor || (action == "handoff" && flag.Name == "original-verdict")
		hasBody = hasBody || flag.Name == "body"
		hasRef = hasRef || flag.Name == "ref"
		hasTakeSeat = hasTakeSeat || flag.Name == "by" || flag.Name == "family" || flag.Name == "claim"
		o.reported = o.reported || flag.Name == "stdout" || flag.Name == "exit"
		bySelector = bySelector || (action == "handoff" && (flag.Name == "by" || flag.Name == "family"))
	})
	var verdictStep int
	var verdictPrefix string
	if hasVerdictAnchor {
		step, prefix, ok := parseResidentVerdictAnchor(o.verdictAnchor)
		if !explicitAction || !hasID || f.NFlag() != 2 || validateResidentPickFlags(f, args) != nil || !ok ||
			!cmd.explicitLedger || cmd.parentDir != "" || !residentScopeLocalPath(cmd.dir) {
			return errLiveResidentVerdict
		}
		verdictStep, verdictPrefix = step, prefix
	}
	if action == "return" {
		if o.claim != "" && !rules.ValidRef(oh.Ref(o.claim)) {
			return errors.New("--claim requires the complete current claim ticket as 64 lowercase hex characters; the claim was not returned")
		}
		if hasBody && !o.shareDraft {
			return errors.New("Use --body only with explicit --share-draft; the claim was not returned")
		}
		if o.shareDraft && (!cmd.materialOnly || strings.TrimSpace(o.body) == "") {
			return errors.New("A failed draft requires explicit --material and --body <draft-file>; the claim was not returned")
		}
		if o.shareDraft && cmd.parentDir != "" {
			return errors.New("A continuation supports ordinary returns but cannot transfer drafts from either ledger; the claim was not returned")
		}
		if resident.IsReturnedDraftReason(o.reason) {
			return errors.New("Draft markers come only from explicit draft sharing and cannot be entered in --reason; the claim was not returned")
		}
	}
	if action == "pending-review" && ticketCount != 0 && (ticketCount != 1 || !rules.ValidRef(oh.Ref(o.ticket))) {
		return errors.New("For pending-review, specify --submission once with a full submission reference of 64 lowercase hex characters")
	}
	if action == "extract" {
		if cmd.parentDir != "" && o.kind == "draft" {
			return errors.New("A continuation cannot extract a failed draft")
		}
		if ticketCount > 0 {
			if ticketCount != 1 || strings.TrimSpace(o.ticket) == "" {
				return errors.New("Specify --submission once with a nonempty current pending submission reference")
			}
			if !cmd.materialOnly || o.kind != "body" || hasRef {
				return errors.New("--submission is only for a pending body in a material ledger (--kind body); do not combine with --ref")
			}
		}
		if o.kind != "draft" && hasTakeSeat {
			return errors.New("--by, --family, and --claim are only for extracting a draft")
		}
		if o.kind == "draft" && (!cmd.materialOnly || hasRef || o.claim == "" ||
			strings.TrimSpace(o.by.Name) == "" || strings.TrimSpace(o.by.Family) == "" || strings.TrimSpace(o.out) == "") {
			return errors.New("To extract a draft, specify --material, --by, --family, --claim, and --out with a new file. Do not use --ref")
		}
	}
	if bySelector && (strings.TrimSpace(o.by.Name) == "" || o.id != "" || o.precedents) {
		return errors.New("Handoff by seat requires a nonempty --by. You may add --family but cannot combine it with --id or --precedents")
	}
	if o.short && action == "handoff" && (!bySelector || hasID) {
		return errors.New("Handoff with --view short requires a seat lookup using --by. Do not combine with --id")
	}
	if o.diff && (bySelector || strings.TrimSpace(o.id) == "") {
		return errors.New("--diff is for handoff or pending review by task ID (--id), not handoff by seat")
	}
	if action == "claim" && o.originalSHA256 != "" && o.pick == "" {
		return errors.New("Use --original-sha256 with a --pick ticket obtained using the same original filter")
	}
	if (o.pick != "" && (hasID || o.next != "")) || (o.next != "" && hasID) {
		return errors.New("Use only one of --id, --next, and --pick")
	}
	if (action == "next" || o.next != "" || o.pick != "") && !cmd.materialOnly {
		return errors.New("next, --next, and --pick require explicit --ledger <volume> --material")
	}
	if action != "handoff" && action != "next" && materialExtract == nil && upstreamTake == nil &&
		o.next == "" && o.pick == "" && strings.TrimSpace(o.id) == "" {
		return errors.New("Specify the task ID with --id")
	}
	if o.precedents && strings.TrimSpace(o.id) == "" {
		return errors.New("Specify the current task with --id to see the precedents sidebar")
	}
	if o.precedents && cmd.parentDir != "" {
		return errors.New("A continuation includes only necessary parent prerequisites verified against their original submissions. It does not search for precedents in the parent ledger")
	}
	if residentRequiresActor(action) && (strings.TrimSpace(o.by.Name) == "" || strings.TrimSpace(o.by.Family) == "") {
		return errors.New("Declare your seat and model family with --by and --family")
	}
	if cmd.explicitLedger && explicitAction && (action == "handoff" || action == "next") {
		if err := cmd.checkLedgerReadTarget(); err != nil {
			return err
		}
	}
	if cmd.materialOnly && action == "question" {
		if amendment {
			return cmd.residentAmendQuestion(ctx, o, o.amend, o.reconsider, o.basis, o.disposition)
		}
		if len(o.scope) != 0 {
			return errors.New("Material-only tasks do not accept Git --scope")
		}
		original, err := readResidentInput(o.original)
		if err != nil {
			return err
		}
		question := resident.MaterialQuestion{
			ID: o.id, Words: o.words, Original: original, Contract: o.contract, Needs: o.needs, Native: o.native}
		var s oh.Snapshot
		if resident.IsProblemDescriptorChecker(question.Native) {
			s, err = resident.FileProblemQuestion(ctx, cmd.dir, question, cmd.materialChecks, counter.ProblemMachine)
		} else {
			s, err = resident.FileCheckedMaterialQuestion(ctx, cmd.dir, question, cmd.materialChecks)
		}
		if err != nil {
			return err
		}
		return cmd.writeRecord(s, s.Log[len(s.Log)-1])
	}
	if o.native != "" {
		return errors.New("Native verifiers are only for --material resident question")
	}

	if cmd.writeReceipt != nil && action == "review" && o.approve == o.reject {
		return errResidentReviewDecision
	}
	// From native dispatch onward, a returned error alone cannot prove
	// what happened to the ledger or to separately archived material.
	cmd.writeReceipt.set(materialWriteUnknown)
	s, at, err := cmd.stageScoped(ctx, !residentRead([]string{action}), true, "")
	if err != nil {
		if o.next != "" {
			return residentNextConflict(err)
		}
		return err
	}
	if why := s.HistoricalRefusal(); why != "" {
		return fmt.Errorf("Cannot resume work from this ledger: %s", why)
	}
	if o.pageNotes && (!cmd.liveVerdictScope(s) || !resident.OrdinaryMaterialWork(s)) {
		return errResidentPageNotesTarget
	}
	if upstreamTake != nil {
		return cmd.residentTakeUpstream(ctx, s, *upstreamTake, o.out)
	}
	if materialExtract != nil {
		return cmd.residentMaterialExtract(ctx, s, o, *materialExtract)
	}
	if hasVerdictAnchor && !cmd.liveVerdictScope(s) {
		return errLiveResidentVerdict
	}
	if o.next != "" && o.next != s.Digest {
		return residentNextConflict(errors.New("The ledger head changed or the digest did not match"))
	}
	if action == "next" || !residentRead([]string{action}) {
		if _, err := resident.Check(ctx, cmd.dir, s); err != nil {
			return err
		}
	}
	switch {
	case action == "next":
		return cmd.writeResidentPick(ctx, s, o.by, o.model, o.originalSHA256)
	case o.pick != "":
		selected, err := resident.ResolveClaimChoiceForOriginal(s, o.by, o.pick, o.originalSHA256)
		if err != nil {
			return err
		}
		o.id = selected.Task
	case o.next != "":
		next := cmd.residentPick(s, o.by)
		if len(next.Available) == 0 {
			return residentNextConflict(errors.New(next.NoClaim))
		}
		first := next.Available[0]
		if first.ReturnHint != "" {
			return residentNextConflict(errors.New(residentNextReturned))
		}
		o.id = first.Task
	}
	if action == "question" {
		return cmd.residentQuestion(ctx, s, at, o)
	}
	if bySelector {
		return cmd.residentResume(ctx, s, o.by, o.short)
	}
	if action == "handoff" && o.id == "" {
		showUses := !explicitAction && cmd.materialOnly && cmd.explicitLedger && residentScopeLocalPath(cmd.dir)
		return cmd.residentMenu(ctx, s, showUses, showUses)
	}
	if action == "extract" && cmd.parentDir != "" && o.bodyPiece != residentBodyPieceList {
		if err := cmd.checkContinuationOutput(o.out); err != nil {
			return err
		}
	}
	if action == "extract" && o.kind == "parent-body" {
		return cmd.residentTakeParentBody(ctx, s, o)
	}
	row, err := lookup(s, o.id)
	if err != nil {
		if o.pageNotes {
			return errResidentPageNotesTarget
		}
		if o.bodyPiece != 0 {
			return errors.New("The selected task was not found in this volume. Check --ledger and --id")
		}
		if len(s.Log) == 0 {
			return fmt.Errorf("Volume %q has no registered tasks. Check which volume --ledger points to", cmd.dir)
		}
		return fmt.Errorf("Volume %q does not contain task %q", cmd.dir, o.id)
	}
	if !resident.IsQuestion(row.Question) {
		return errors.New("This is not a manual resident task")
	}
	if !cmd.materialOnly && row.Question.Material != "" {
		return errors.New("For material-only tasks, use oh --ledger <volume> --material resident")
	}
	if action == "pending-review" && o.ticket != "" && (row.Status != oh.Pending || oh.Ref(o.ticket) != s.ReviewTicket(row.Task)) {
		return errors.New("The submission reference is not this task's current pending submission. No other submissions were opened. Check resident next again")
	}
	if action == "preflight" && !resident.IsProblem(row.Question) && !resident.IsPrefixProblem(row.Question) &&
		!resident.IsPackedProblem(row.Question) && !countercheck.IsSegment(row.Question.MaterialChecker) {
		return errors.New("preflight requires an original counter-problem/v1, counter-segment/v1, counter-prefix/v1, or counter-packed/v1 task. Nothing was submitted or approved")
	}
	var pageAnchor oh.Ref
	if o.pageNotes {
		pageAnchor = resident.PageNoteAnchor(s, row.Task)
		if pageAnchor == "" || o.pageNotesAnchor != "" && o.pageNotesAnchor != pageAnchor {
			return errResidentPageNotesTarget
		}
	}
	archive, err := resident.Open(cmd.dir)
	if err != nil {
		return err
	}
	if action == "preflight" {
		return cmd.residentPreview(ctx, archive, s, row, o.body)
	}
	detail, err := archive.Detail(ctx, s, row)
	if err != nil {
		if o.pageNotes {
			return errResidentPageNotesTarget
		}
		return err
	}
	if o.pageNotes {
		return cmd.writeResidentPageNotes(ctx, archive, s, detail, pageAnchor)
	}
	if hasVerdictAnchor {
		return cmd.writeLiveResidentVerdicts(s, detail, verdictStep, verdictPrefix)
	}
	cmd.residentContinuationLinks(&detail)
	var revision *residentDiff
	var takeEvidence string
	if cmd.materialOnly && (action == "handoff" || action == "pending-review" && row.Status == oh.Pending) {
		revision, err = readResidentDiff(ctx, archive, s, detail, o.diff)
		if err != nil {
			return err
		}
		takeEvidence = cmd.residentTakeEvidenceCommand(s, detail)
	}
	switch action {
	case "handoff":
		ordinaryHandoff := explicitAction && hasID && f.NFlag() == 1 && cmd.liveVerdictScope(s) && resident.OrdinaryMaterialWork(s)
		if ordinaryHandoff {
			detail.Boundary += " If authorized to read the whole ledger, use resident summary to see task states or resident extract --catalog to locate materials from past external reviews. These are not included in the current task."
		}
		read := residentHandoffRead{
			residentRetryRead: residentRetryRead{
				residentReviewRead: residentReviewRead{
					Detail: detail, ReviewGuide: cmd.residentReviewGuide(s, row),
					TakeEvidenceCommand: takeEvidence, Revision: revision,
				},
				RetryGuide: cmd.residentRetryGuide(s, detail),
			},
			residentDraftRead: cmd.residentDraftGuide(ctx, archive, s, row),
			SubmitGuide:       cmd.residentSubmitGuide(ctx, archive, s, detail, false),
			PreviousReturn:    cmd.residentReturnHandoff(s, detail),
		}
		if ordinaryHandoff {
			read.Recovery = readResidentRecovery(s, detail)
		}
		if explicitAction && hasID && f.NFlag() == 1 && cmd.liveVerdictScope(s) {
			read.PageAnchor = resident.PageNoteAnchor(s, row.Task)
			if read.PageAnchor != "" {
				page := resident.KeptMaterialPage{Task: row.Task, QuestionRef: detail.QuestionRef, PageAnchor: read.PageAnchor}
				read.LocalPageKeeps, read.LocalPageKeepsWarning = cmd.keptPageMaterialIndex(ctx, page)
				var skipped bool
				read.PageNotes, skipped = archive.ReadPageNotes(ctx, cmd.dir, s, row.Task)
				if len(read.PageNotes) != 0 {
					read.PageNotesMeaning = residentPageNoteMeaning
				}
				if skipped {
					read.PageNotesWarning = residentPageNoteWarning
				}
			}
		}
		if explicitAction && hasID {
			read.residentVerdictPageLink = cmd.recentResidentVerdictLink(s, row.Task)
			if ordinaryHandoff {
				read.PreviousVerdict = cmd.residentPreviousVerdict(row, read.residentVerdictPageLink.location)
			}
		}
		if cmd.materialOnly {
			read.InputMatch = cmd.residentRecordedInputMatch(s, detail)
			read.SegmentFacts = readResidentSegmentFacts(ctx, archive, detail)
			read.ReviewFollowups, err = archive.ReviewFollowups(ctx, s, detail)
			if err != nil {
				return err
			}
			if len(read.ReviewFollowups) != 0 {
				read.ReviewFollowupMeaning = resident.ReviewFollowupBoundary
			}
		}
		if o.precedents {
			hints, err := precedent.Find(ctx, cmd.dir, s, o.id)
			if err != nil {
				return err
			}
			if hints == nil {
				hints = []precedent.Hint{}
			}
			return cmd.write(struct {
				residentHandoffRead
				Precedents []precedent.Hint `json:"precedents"`
			}{residentHandoffRead: read, Precedents: hints})
		}
		if explicitAction && hasID {
			return cmd.writeResidentUpstreamHandoff(s, read)
		}
		return cmd.write(read)
	case "pending-review":
		if row.Status != oh.Pending {
			return errors.New("This task has no current pending submission")
		}
		read := residentReviewRead{
			Detail: detail, ReviewGuide: cmd.residentReviewGuide(s, row),
			TakeEvidenceCommand: takeEvidence, Revision: revision,
		}
		onlySelection := f.NFlag() == 1 || (f.NFlag() == 2 && o.ticket != "")
		if read.ReviewGuide != nil && explicitAction && hasID && onlySelection &&
			cmd.liveVerdictScope(s) && resident.OrdinaryMaterialWork(s) && resident.PageNoteAnchor(s, row.Task) != "" {
			read.OriginalPageHint = "After an independent reading, revisit the entire task page only if separately authorized; it can include the claim ticket and indexes of retained material. Treat any pageNotes as leads, not as review evidence. " +
				residentPickReadCommand(cmd.residentLedgerCommand()+" resident", "handoff", row.Task)
		}
		return cmd.residentPendingReview(ctx, archive, s, read)
	case "extract":
		if o.kind == "draft" {
			return cmd.residentTakeDraft(ctx, archive, s, detail, o)
		}
		return cmd.residentExtract(ctx, archive, s, detail, o)
	case "claim":
		if o.originalSHA256 != "" && detail.OriginalRef != o.originalSHA256 {
			return errors.New("The checked original did not match the SHA256 expected for this claim. No claim was made")
		}
		if o.short && row.Question.MaterialChecker != "" {
			return errResidentShortNative
		}
		if strings.TrimSpace(o.model) == "" {
			return errors.New("Declare your model version with --model")
		}
		if release := residentRelease(s); release == nil || release.MaxUSDCents != 0 {
			return errors.New("No zero-dollar release authorization has been recorded. Registering a task does not open it for claims")
		}
		upstream, err := cmd.residentUpstream(ctx, archive, s, row)
		if err != nil {
			return err
		}
		detail.Upstream, err = archive.Links(ctx, s, upstream)
		if err != nil {
			return err
		}
		cmd.residentContinuationLinks(&detail)
		claimed, current, packet, err := cmd.residentClaim(ctx, archive, s, at, detail, upstream, o.by, o.model, operatorWrite)
		if err != nil {
			if o.next != "" {
				return residentNextConflict(err)
			}
			return err
		}
		detail.Task, detail.Packet = current, packet
		if o.short {
			work := cmd.residentResumeWork(ctx, archive, claimed, detail, true)
			meaning := "The ledger has recorded this claim ticket. " + residentShortMeaning
			if cmd.addResidentUpstreamArgv(claimed, current, work.Upstream) {
				meaning += " " + residentUpstreamArgvMeaning
			}
			return cmd.materialReplyError(cmd.publishResidentShort(ctx, claimed, residentResumeView{
				State: "held", Meaning: meaning, Work: &work,
			}))
		}
		submitGuide := cmd.residentSubmitGuide(ctx, archive, claimed, detail, true)
		if submitGuide != nil && residentShiftQuestion(current.Question) && current.Submission == nil && current.Ticket == "" {
			submitGuide.Instructions += " " + residentShiftSendGuide
		}
		read := residentClaimRead{Detail: detail, BodyGuide: residentDraftFileGuide, RetryGuide: cmd.residentRetryGuide(claimed, detail),
			residentDraftRead: cmd.residentDraftGuide(ctx, archive, claimed, current),
			SubmitGuide:       submitGuide,
			ReturnCommand:     cmd.residentReturnCommand(detail),
			PreviousReturn:    cmd.residentReturnHandoff(claimed, detail)}
		return cmd.materialReplyError(cmd.writeResidentClaimRead(claimed, read))
	case "submit":
		return cmd.residentSubmit(ctx, archive, s, at, detail, o)
	case "review":
		return cmd.residentReview(ctx, archive, s, at, detail, o)
	case "return":
		if o.claim == "" || strings.TrimSpace(o.reason) == "" {
			return errors.New("Returning a claim requires the current --claim and a --reason. Only a different person can reject a pending submission")
		}
		if o.shareDraft {
			return cmd.residentReturnDraft(ctx, archive, s, detail, o)
		}
		if o.shift {
			if err := cmd.checkResidentShift(ctx, archive, s, detail, o); err != nil {
				return err
			}
		}
		_, err := cmd.append(ctx, s, oh.Entry{Task: o.id, Waste: &oh.Waste{
			By: o.by, Claim: oh.Ref(o.claim), Reason: o.reason}})
		return err
	}
	return errors.New("Unknown resident action")
}

func parseResidentVerdictAnchor(value string) (int, string, bool) {
	stepText, prefix, found := strings.Cut(value, ":")
	step, err := strconv.Atoi(stepText)
	return step, prefix, found && err == nil && step > 0 && strconv.Itoa(step) == stepText && residentScopeAnchor.MatchString(prefix)
}

func residentAmendmentFlag(arg string) bool {
	name, _, _ := strings.Cut(arg, "=")
	switch name {
	case "--amend", "-amend", "--re-review", "-re-review", "--basis", "-basis", "--disposition", "-disposition":
		return true
	}
	return false
}

func (cmd command) residentQuestion(ctx context.Context, s oh.Snapshot, at revision, o residentOptions) error {
	if hasMaterialQuestions(s) {
		return errors.New("This volume already has material tasks. Register them explicitly with --material resident question, and use a separate volume for Git tasks")
	}
	release := residentRelease(s)
	if release == nil || release.MaxUSDCents != 0 {
		return errors.New("An authorized operator must use release to establish a zero-dollar volume before manual resident work. An unreleased volume with older submissions cannot be released retroactively. The task was not registered")
	}
	if !resident.KnownContract(o.contract) {
		return fmt.Errorf("Unknown external verification contract %q", o.contract)
	}
	raw, err := readResidentInput(o.original)
	if err != nil {
		return err
	}
	if !resident.JSONObject(raw) {
		return errors.New("The original must be exactly one UTF-8 JSON object")
	}
	for _, need := range o.needs {
		dependency, err := lookup(s, need)
		if err != nil {
			return fmt.Errorf("Prerequisite: %w", err)
		}
		if dependency.Question.Material != "" {
			return fmt.Errorf("A Git task cannot depend on material task %q", need)
		}
	}
	if err := resident.RejectHostedLedgerWrite(cmd.dir, &s); err != nil {
		return err
	}
	if s.Digest == "" {
		if err := resident.CheckLedgerWriteDirectory(cmd.dir, s); err != nil {
			return err
		}
	}
	archive, err := resident.Create(cmd.dir)
	if err != nil {
		return err
	}
	ref, err := archive.Put(ctx, raw)
	if err != nil {
		return err
	}
	if len(o.scope) == 0 {
		o.scope = []string{resident.MaterialScope}
	}
	if strings.TrimSpace(o.words) == "" {
		o.words = o.id
	}
	check := []string{resident.CheckName, string(ref)}
	if o.contract != "" {
		check = append(check, o.contract)
	}
	_, err = cmd.append(ctx, s, oh.Entry{Task: o.id, Question: &oh.Question{
		Kind: oh.Research, Words: o.words, Check: check,
		Base: at.commit, Scope: o.scope, Needs: o.needs,
	}})
	return err
}

func (cmd command) residentUpstream(ctx context.Context, archive resident.Archive, s oh.Snapshot, row oh.Row) ([]oh.Use, error) {
	return archive.CurrentUpstream(ctx, s, row)
}

func (cmd command) materialWork() resident.MaterialWork {
	if cmd.parentDir != "" {
		return resident.NewMaterialWork(cmd.dir, cmd.parentDir, cmd.ledger)
	}
	return resident.NewMaterialWork(cmd.dir, "", nil)
}

// Sign the packet against the snapshot that supplied the selected question.
// Never refresh this snapshot to sign a different claim after a concurrent write.
func (cmd command) residentClaim(ctx context.Context, archive resident.Archive, s oh.Snapshot, at revision, detail resident.Detail, upstream []oh.Use, by oh.Actor, model string, source appendSource) (oh.Snapshot, oh.Row, *resident.Packet, error) {
	row := detail.Task
	if cmd.materialOnly && source == operatorWrite && resident.OrdinaryMaterialWork(s) {
		claim, err := cmd.materialWork().Claim(ctx, s, by, model, row.Task)
		return claim.Snapshot, claim.Row, claim.Packet, err
	}
	if !cmd.materialOnly {
		if err := resident.RejectHostedLedgerWrite(cmd.dir, &s); err != nil {
			return s, row, nil, err
		}
	}
	ref, packet, err := archive.WriteClaimPacket(ctx, detail, upstream, at.commit, at.tree)
	if err != nil {
		return s, row, nil, err
	}
	claim := oh.Claim{By: by, Model: model, Packet: ref}
	cmd.stdout = io.Discard
	cmd.writeReceipt = nil // The claim reply is emitted later, not by this append.
	s, err = cmd.appendFrom(ctx, s, source, oh.Entry{Task: row.Task, Claim: &claim})
	if err != nil {
		return s, row, nil, err
	}
	record := s.Log[len(s.Log)-1]
	row, err = lookup(s, row.Task)
	if err != nil {
		return s, row, nil, err
	}
	if row.ClaimRef != rules.Ticket(record.Step, record.Ref) || row.Claim == nil || *row.Claim != claim {
		return s, row, nil, errors.New("Could not confirm the newly issued claim ticket")
	}
	return s, row, packet, nil
}

func (cmd command) residentSubmit(ctx context.Context, archive resident.Archive, s oh.Snapshot, at revision, detail resident.Detail, o residentOptions) error {
	if o.claim == "" || oh.Ref(o.claim) != detail.Task.ClaimRef || detail.Packet == nil {
		return errors.New("Submit with the current --claim")
	}
	upstream, err := cmd.residentUpstream(ctx, archive, s, detail.Task)
	if err != nil {
		return err
	}
	if at.commit != detail.Packet.Commit || at.tree != detail.Packet.Tree || !slices.Equal(upstream, detail.Packet.Upstream) {
		return errors.New("The Git version or a prerequisite changed since the claim packet was issued. Use resident return before claiming again")
	}
	if len(o.evidence) != 0 {
		body, err := cmd.submitEvidenceBody(s, detail, o)
		if err != nil {
			return err
		}
		return cmd.fileResidentSubmission(ctx, archive, s, at, detail, upstream, o.by, body, operatorWrite)
	}
	body, err := readResidentFlagInput(o.body, residentBodyFileGuide)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(body)) == "" {
		return errors.New("Submission body must not be empty")
	}
	return cmd.fileResidentSubmission(ctx, archive, s, at, detail, upstream, o.by, body, operatorWrite)
}

func (cmd command) fileResidentSubmission(ctx context.Context, archive resident.Archive, s oh.Snapshot, at revision, detail resident.Detail, upstream []oh.Use, by oh.Actor, body []byte, source appendSource) error {
	if cmd.materialOnly && source == operatorWrite && resident.OrdinaryMaterialWork(s) {
		submission, err := cmd.materialWork().Submit(ctx, s, by, detail.Task.Task, detail.Task.ClaimRef, body)
		if submission.Record.Step != 0 {
			if outputErr := cmd.writeRecord(submission.Snapshot, submission.Record); outputErr != nil {
				// Native submission can return a record with an error. Its
				// successful result, not Step, proves the submission.
				if err == nil {
					outputErr = cmd.materialReplyError(outputErr)
				}
				return outputErr
			}
		}
		return err
	}
	if err := archive.CheckAmendmentBody(ctx, s, detail, body); err != nil {
		return err
	}
	if !cmd.materialOnly {
		if err := resident.RejectHostedLedgerWrite(cmd.dir, &s); err != nil {
			return err
		}
	}
	ref, _, err := archive.WriteSubmissionMaterials(ctx, detail, upstream, body)
	if err != nil {
		return err
	}
	scope := ref
	if detail.Task.Question.Material != "" {
		scope = detail.Task.Question.Material
	} else if !resident.OnlyMaterial(detail.Task.Question) {
		files, err := cmd.repo.tracked(ctx, at.commit)
		if err != nil {
			return err
		}
		scope = scopeDigest(files, detail.Task.Question.Scope)
	}
	_, err = cmd.appendFrom(ctx, s, source, oh.Entry{Task: detail.Task.Task, Submission: &oh.Submission{
		Commit: at.commit, Tree: at.tree, Scope: scope,
		By: by, Claim: detail.Task.ClaimRef, CheckInput: ref}})
	return err
}

func (cmd command) residentReview(ctx context.Context, archive resident.Archive, s oh.Snapshot, at revision, detail resident.Detail, o residentOptions) error {
	row := detail.Task
	if row.Status != oh.Pending || o.ticket == "" || oh.Ref(o.ticket) != s.ReviewTicket(o.id) {
		return errors.New("This is not the current pending submission. Retrieve a fresh pending-review packet")
	}
	if at.commit != row.Submission.Commit || at.tree != row.Submission.Tree {
		return fmt.Errorf("The pending submission is bound to %s. Use --at to select that commit; a different version will not be reviewed instead", row.Submission.Commit)
	}
	if strings.TrimSpace(o.reason) == "" {
		return errors.New("Provide the independent reviewer's --reason")
	}
	if o.approve == o.reject {
		return errResidentReviewDecision
	}
	native := row.Question.MaterialChecker != ""
	if native && (o.reported || o.contract != "") {
		return errors.New("A native verdict is replayed from the bound manifest only. Do not supply --exit, --stdout, or an external --contract")
	}
	if !native && o.exit < 0 {
		return errors.New("Provide the external verifier's actual --exit, and add --reject to record a rejection")
	}
	contract := detail.Contract
	if o.contract != "" {
		if contract != "" {
			return errors.New("The task already fixes an external verification contract. --contract cannot override it")
		}
		contract = o.contract
	}
	if o.matchInputs && (contract != "" || !cmd.residentCanMatchInputs(s, row)) {
		cmd.writeReceipt.set(materialWriteNotStarted)
		return errResidentInputMatchScope
	}
	review := &oh.Verification{Submission: oh.Ref(o.ticket), Commit: row.Submission.Commit,
		Tree: row.Submission.Tree, By: o.by, DecidedBy: o.by.Name, Approved: o.approve, Reason: o.reason}
	entry := oh.Entry{Task: o.id, Verification: review}
	if !s.ReviewIndependent(entry) {
		return errors.New("Neither the submitter nor anyone from their model family can review this submission")
	}
	upstream, err := cmd.residentUpstream(ctx, archive, s, row)
	if err != nil {
		return err
	}
	if !slices.Equal(upstream, detail.Submission.Upstream) {
		return errors.New("A prerequisite submission has changed; the old receipt cannot be accepted")
	}
	if native {
		return cmd.nativeReview(ctx, archive, s, row, entry)
	}
	if o.approve {
		if err := archive.CheckAmendmentBody(ctx, s, detail, []byte(detail.Body)); err != nil {
			return err
		}
	}
	stdout, err := readResidentFlagInput(o.stdout, residentStdoutFileGuide)
	if err != nil {
		return err
	}
	if err := resident.CheckReport(stdout, o.exit, o.approve, contract); err != nil {
		return err
	}
	if o.matchInputs && o.approve {
		if err := checkResidentInputReport(stdout, detail, review.Submission); err != nil {
			cmd.writeReceipt.set(materialWriteNotStarted)
			return err
		}
	}
	if !cmd.materialOnly {
		if err := resident.RejectHostedLedgerWrite(cmd.dir, &s); err != nil {
			return err
		}
	}
	stdoutRef, err := archive.Put(ctx, stdout)
	if err != nil {
		return err
	}
	ref, err := archive.WriteExternalReceipt(ctx, detail, resident.Receipt{Task: o.id, Submission: review.Submission,
		Commit: review.Commit, Tree: review.Tree, Input: row.Submission.CheckInput, Stdout: stdoutRef,
		Exit: o.exit, Approved: review.Approved, By: o.by, Reason: o.reason, Contract: contract})
	if err != nil {
		return err
	}
	var receipt oh.Receipt
	if row.Question.Material != "" {
		receipt = oh.NewMaterialReceipt(row.Submission.CheckInput, row.Question.Check, o.exit, ref)
	} else {
		receipt = oh.NewReceipt(review.Commit, review.Tree, row.Question.Check, o.exit, ref)
	}
	review.After = &receipt
	_, err = cmd.append(ctx, s, entry)
	if err != nil {
		return err
	}
	if !o.approve {
		cmd.writeReceipt.set(materialWriteCommittedRejected)
		return errors.New("A verdict rejecting the submission was recorded. The task can be claimed again. This is not disproof")
	}
	return nil
}
