package entry

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/internal/nativeio"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// LocalTaskCarry is used only by the explicit local CLI. The task compiler is
// supplied by the same host that implements --trusted-rule.
type LocalTaskCarry struct {
	Root, WorkRoot, Output, History, ABI string
	RulePaths, Parents                   []string
	ReferencesOnly                       bool
	ExpectedMain                         *MainCarryPin    // receive into a new working copy
	ReviewMain                           *MainCarryReview // publish a new parcel, not a working copy
	OpenRule                             func(string) ([]byte, os.FileInfo, error)
	CompileRule                          func(root string, sources [][]byte) (Engine, string, error)
}

// MainCarryReview pins the living head separately from the original handoff
// receipt. Inspect gets a cut captured by carry itself, before any staging
// and with no owner lock held. Returning an error leaves no new parcel.
type MainCarryReview struct {
	Original, Cut MainCarryPin
	Inspect       func(timeline.History, string) error
}

// CarryLocalTask publishes the selected committed history. The original main
// path verifies recorded adoption against a whole matched work book. Explicit
// references-only carry keeps the ledger bytes but does not verify those sources.
func CarryLocalTask(ctx context.Context, options LocalTaskCarry) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !valid(options.History) || len(options.RulePaths) == 0 || len(options.RulePaths) > 16 {
		return "", bad("carry requires an explicit history name and 1–16 trusted rules")
	}
	if options.ReferencesOnly {
		if options.WorkRoot != "" {
			return "", bad("--references-only does not accept --work-root")
		}
	} else if options.History != "main" || len(options.Parents) != 0 || len(options.RulePaths) != 1 {
		return "", bad("Non-main histories, parent histories, and successor rules require explicitly selecting --references-only")
	}
	if options.ExpectedMain != nil && (options.ReferencesOnly || options.WorkRoot != "") {
		return "", bad("resume accepts only a full main with no work book")
	}
	if review := options.ReviewMain; review != nil && (options.ExpectedMain != nil ||
		options.ReferencesOnly || options.WorkRoot != "" || review.Inspect == nil) {
		return "", bad("Resident save accepts only a full main with no work book and cannot write a copy marker")
	}
	names := append([]string{options.History}, options.Parents...)
	for _, name := range names {
		if !valid(name) {
			return "", bad("History names use 1–63 lowercase letters, digits, underscores, or hyphens, and must start with a letter or digit")
		}
	}

	options.RulePaths = append([]string(nil), options.RulePaths...)
	locations := []*string{&options.Root, &options.Output}
	for i := range options.RulePaths {
		locations = append(locations, &options.RulePaths[i])
	}
	if options.WorkRoot != "" {
		locations = append(locations, &options.WorkRoot)
	}
	if err := cleanCarryLocations(locations...); err != nil {
		return "", err
	}
	if options.OpenRule == nil || options.CompileRule == nil {
		return "", bad("carry requires an explicitly selected task-v1 rule")
	}
	if err := options.checkMainReviewSource(); err != nil {
		return "", err
	}
	pin := options.ExpectedMain
	if review := options.ReviewMain; review != nil {
		pin = &review.Cut
	}
	sources, sourceInfo, err := openCarryRules(options, options.RulePaths)
	if err != nil {
		return "", err
	}
	if pin != nil && !pin.MatchesRule(sources[0]) {
		return "", bad("The source bytes of the explicitly selected rule changed; the replacement rule was not run")
	}
	engine, lastLaw, err := options.CompileRule(options.Root, sources)
	if err != nil {
		return "", err
	}
	world, err := engine.find(engine.LocalTaskRuleID)
	if err != nil {
		return "", err
	}
	bookDir := filepath.Join(options.Root, world.ID)
	session := engine.session(world)
	selection := carrySelection{names: names, lineage: options.ReferencesOnly}
	original, err := selection.capture(session, bookDir)
	if err != nil {
		return "", err
	}
	book := original[0].History()
	if pin != nil {
		head, digest := original[0].Head()
		if world.ID != pin.World || head != pin.Head || digest != pin.Digest {
			if options.ReviewMain != nil {
				return "", bad("The current head is not the step just verified; nothing was saved. Reopen and select again")
			}
			return "", bad("The full volume's native committed head does not match the receipt; no copy was saved")
		}
	}
	workPath := options.WorkRoot
	if options.ReferencesOnly {
		view, err := world.View(book.States[len(book.States)-1])
		if err != nil || view["law"] != lastLaw {
			return "", bad("The last explicitly selected rule is not the rule for the selected history's final head")
		}
	} else {
		recorded, err := carryRecordedActions(book)
		if err != nil {
			return "", err
		}
		if len(recorded) == 0 && workPath != "" {
			return "", bad("This main history has no recorded tickets; omit --work-root and carry only the world")
		}
		if len(recorded) != 0 && workPath == "" {
			return "", bad("This main history has recorded tickets; explicitly select the relevant complete work book and its materials with --work-root")
		}
	}

	if review := options.ReviewMain; review != nil {
		if err := review.Inspect(book, string(sources[0])); err != nil {
			return "", err
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}

	sourceDirs := selection.sourcePaths(bookDir)
	if workPath != "" {
		sourceDirs = append(sourceDirs, workPath)
	}
	return resident.PublishBundle(options.Output, sourceDirs, func(stage string) error {
		stageRoot, err := selection.writeHistories(stage, world.ID, original)
		if err != nil {
			return err
		}
		stagedRules := make([]string, len(sources))
		for i, source := range sources {
			stagedRules[i] = filepath.Join(stage, carryRuleName(i))
			if err := writeCarryFile(stagedRules[i], source); err != nil {
				return err
			}
		}
		stagedSources, _, err := openCarryRules(options, stagedRules)
		if err != nil {
			return err
		}
		for i, source := range stagedSources {
			if !bytes.Equal(sources[i], source) {
				return bad("The pending rule does not match the explicitly selected source")
			}
		}
		fresh, stagedLaw, err := options.CompileRule(stageRoot, stagedSources)
		if err != nil {
			return err
		}
		if stagedLaw != lastLaw {
			return bad("The pending final rule does not match the identity of the selected history's final-head rule")
		}
		freshWorld, err := fresh.find(world.ID)
		if err != nil {
			return err
		}
		staged, err := selection.verifyCopies(fresh.session(freshWorld), filepath.Join(stageRoot, world.ID), original)
		if err != nil {
			return err
		}
		var workDigest string
		var steps []string
		if workPath != "" {
			replayed := staged[0].History()
			stagedActions, err := carryRecordedActions(replayed)
			if err != nil {
				return err
			}
			stageWork := filepath.Join(stage, "work")
			work, err := resident.CopyMaterial(ctx, residenceLedger(workPath), stageWork, "")
			if err != nil {
				return err
			}
			steps, err = verifyCarryActions(ctx, freshWorld, replayed, staged[0], stagedActions, stageWork, work)
			if err != nil {
				return err
			}
			workDigest = work.Digest
		}
		if options.ReferencesOnly {
			if err := writeReferenceCarryReadMe(stage, options.ABI, world.ID, names, sources, original); err != nil {
				return err
			}
		} else if err := writeCarryReadMe(stage, options.ABI, world.ID, sources[0], book, workDigest, steps); err != nil {
			return err
		}
		if options.ExpectedMain != nil {
			if err := writeCarryFile(filepath.Join(stage, mainCarryWorkMarker), []byte(options.ExpectedMain.workMarker())); err != nil {
				return err
			}
		}
		if err := options.checkMainReviewSource(); err != nil {
			return err
		}
		if err := selection.recheckSource(session, bookDir, original); err != nil {
			return err
		}
		currentSources, currentInfo, err := openCarryRules(options, options.RulePaths)
		if err != nil {
			return err
		}
		for i, source := range currentSources {
			if !os.SameFile(sourceInfo[i], currentInfo[i]) || !bytes.Equal(sources[i], source) {
				return bad("The original explicitly selected rule changed during carry; nothing was published")
			}
		}
		return ctx.Err()
	})
}

func (options LocalTaskCarry) checkMainReviewSource() error {
	review := options.ReviewMain
	if review == nil {
		return nil
	}
	bundle := filepath.Dir(options.Root)
	if filepath.Base(options.Root) != "histories" ||
		options.RulePaths[0] != filepath.Join(bundle, "task.star") ||
		review.Cut.World != review.Original.World || review.Cut.RuleHash != review.Original.RuleHash {
		return bad("Not bound to this trusted main working copy; nothing was saved")
	}
	current, err := ReadMainCarryPin(bundle, options.ABI, true)
	if err != nil {
		return err
	}
	if current != review.Original {
		return bad("The original receipt or copy marker has changed; nothing was saved. Reopen and select again")
	}
	return nil
}

func openCarryRules(options LocalTaskCarry, paths []string) ([][]byte, []os.FileInfo, error) {
	sources, info := make([][]byte, len(paths)), make([]os.FileInfo, len(paths))
	for i, path := range paths {
		var err error
		sources[i], info[i], err = options.OpenRule(path)
		if err != nil {
			return nil, nil, err
		}
	}
	return sources, info, nil
}

func carryRuleName(index int) string {
	if index == 0 {
		return "task.star"
	}
	return fmt.Sprintf("task-%d.star", index+1)
}

func writeReferenceCarryReadMe(stage, abi, world string, names []string, laws [][]byte, histories []*timeline.Committed) error {
	var text strings.Builder
	fmt.Fprintf(&text, `Rule ABI: %s
World: %s
Only committed original history bytes are carried, without sanitization. Text already in the histories (including prompts, original data, and recorded-source references) and all original rule text may contain private material; share only with people authorized to read it.
This bundle has no work book, recorded sources have not been checked, and it is unsigned. Verification read the complete explicitly selected ancestor histories; carried ancestors include only the prefixes inherited by the selected leaf and may not reach their original final heads; the selected history's original head is unchanged.

`, abi, world)
	flags := make([]string, 0, 2*len(laws))
	for i, law := range laws {
		name := carryRuleName(i)
		fmt.Fprintf(&text, "%s source SHA-256: %x\n", name, sha256.Sum256(law))
		flag := "--trusted-next"
		if i == 0 {
			flag = "--trusted-rule"
		} else if i == 1 {
			flag = "--trusted-fork"
		}
		flags = append(flags, flag, name)
	}
	for i, captured := range histories {
		h := captured.History()
		fmt.Fprintf(&text, "History %s: %d steps; bundled cut %s\n", names[i], len(h.States)-1, h.Digest)
	}
	forkChild := len(names) - 2
	for _, event := range histories[0].History().Events {
		switch event.Kind {
		case "fork":
			if forkChild < 0 || event.Parent != names[forkChild+1] {
				return bad("Native fork and carried ancestor order do not match")
			}
			fmt.Fprintf(&text, "Native fork: child history %s, step %d, physical position %d, parent history %s\n", names[forkChild], event.Step, event.Position, event.Parent)
			forkChild--
		case "step":
			_, source, err := DecodeRecordedTaskInput(event.Payload)
			if err != nil {
				return err
			}
			if source != nil {
				fmt.Fprintf(&text, "Original recorded source: step %d, physical position %d (work book not checked)\n", event.Step, event.Position)
			}
		}
	}
	if forkChild >= 0 {
		return bad("Native fork has no corresponding child history")
	}
	text.WriteString(`
The first history is the selected leaf; the others are ancestor prefixes. To verify the cut with a version that supports --inspect-fork, set --history to the child history listed above, not the parent. To inspect the original recorded source, select this leaf and use --at for the source step with a version that supports decide --inspect-source; use the same complete rule chain as above (see verify below for flags and ordering); you must explicitly attach the corresponding work book; tickets were not checked in this bundle.
`)
	writeTaskCarryHandoff(&text, strings.Join(flags, " "), world, names[0])
	return writeCarryFile(filepath.Join(stage, "READ-ME.txt"), []byte(text.String()))
}

type carryRecordedAction struct {
	step     int
	recorded *recordedResidentAction
}

func carryRecordedActions(book timeline.History) ([]carryRecordedAction, error) {
	if book.ForkDigest != "" || len(book.States) == 0 {
		return nil, bad("carry accepts only a committed, unbranched task-v1 main history")
	}
	var actions []carryRecordedAction
	for _, event := range book.Events {
		if event.Kind == "fork" {
			return nil, bad("carry does not accept any branched history")
		}
		if event.Kind != "step" {
			continue
		}
		recorded, err := decodeRecordedResidentAction(event.Payload)
		if err != nil {
			return nil, err
		}
		if recorded != nil {
			actions = append(actions, carryRecordedAction{step: event.Step, recorded: recorded})
		}
	}
	return actions, nil
}

func verifyCarryActions(ctx context.Context, world pack.World, book timeline.History, committed *timeline.Committed, recorded []carryRecordedAction, workPath string, work oh.Snapshot) ([]string, error) {
	steps := make([]string, 0, len(recorded))
	for _, event := range recorded {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		at := event.step - 1
		before, err := committed.PrefixDigest(at)
		if err != nil {
			return nil, err
		}
		envelope := event.recorded
		question, err := recordedTaskQuestion(world, book.States[at], "main", at, before, envelope.action)
		if err != nil {
			return nil, err
		}
		offer, err := recordedResidentOffer(envelope.Source, question)
		if err != nil {
			return nil, err
		}
		if _, err := verifyResidentSuggestionSnapshot(ctx, workPath, work, envelope.Source, offer, envelope.Input); err != nil {
			return nil, fmt.Errorf("The recorded ticket at step %d cannot be verified in the selected work book: %w", event.step, err)
		}
		steps = append(steps, strconv.Itoa(event.step))
	}
	return steps, nil
}

func writeCarryReadMe(stage, abi, world string, source []byte, book timeline.History, workDigest string, steps []string) error {
	list := "none"
	work := "No work book included."
	inspect := ""
	if workDigest != "" {
		list = strings.Join(steps, ", ")
		work = fmt.Sprintf(`Verified work book digest: %s
The work book and its referenced materials are carried as a whole, not as a single task; other materials that cannot be carried must not be selected.`, workDigest)
		inspect = fmt.Sprintf(`
To verify recorded tickets separately, remain at the root of the copy bundle and run:
origin-world decide --inspect-source --trusted-rule task.star --root histories --world %s --history main --at STEP --work-root "$PWD/work"
Replace STEP with one of the recorded ticket steps listed above. The work-root argument must be an absolute path to work inside the copy bundle.

`, world) + ResidentSourceReadGuide + "\n"
	}
	var text strings.Builder
	text.WriteString(mainCarryVersion + "\n")
	fmt.Fprintf(&text, `Rule ABI: %s
World: %s
task.star source SHA-256: %x
Verified main digest: %s
Main step: %d
Recorded ticket steps: %s

%s
Only provide the full original package to people authorized to read it; existing text in the history and work materials will not be removed.
`, abi, world, sha256.Sum256(source), book.Digest, len(book.States)-1, list, work)
	if workDigest == "" {
		text.WriteString(`
Full-bundle seating: explicitly select the full bundle directory that directly contains task.star, READ-ME.txt, and histories. From the directory containing a trusted terminal program that supports full-bundle seating, use a local interactive terminal:
Linux: ./origin-world sit --bundle "<absolute path to this full bundle folder>"
Inspect the rule first. Only explicit trust allows the CLI to create and open a working copy.
When using source, first build the terminal program outside the source checkout, into a persistent directory you can write to; do not use go run to open a bundle. The copy is written under resumed-worlds in the local workspace: usually beside the program for portable or self-built versions, and under the installation workspace for the installed version.
Place received originals outside resumed-worlds before opening them. Next time, explicitly select the copy directory listed in the receipt, then confirm whether to resume it; reopening the original will not recover the old copy.

Programs that do not support full-bundle seating can still use the following steps:
`)
	}
	writeTaskCarryHandoff(&text, "--trusted-rule task.star", world, "main")
	text.WriteString(inspect)
	return writeCarryFile(filepath.Join(stage, "READ-ME.txt"), []byte(text.String()))
}

func writeTaskCarryHandoff(text *strings.Builder, ruleFlags, world, history string) {
	fmt.Fprintf(text, `
To resume, first copy the entire bundle (including owner.lock inside history directories) to a new local directory authorized for read/write access; do not substitute a link for a copy. Keep the received bundle unchanged. This bundle grants no permissions and will not execute automatically.
Review every rule in the package first. Verification is not consent. Only after explicitly trusting the selected rule, run the command below from the copy directory that contains task.star.

origin-world verify %s --root histories --world %s --history %s --json

Confirm verified is true, and that world, history, head, and digest each match the world, selected history, step count, and ledger head listed above; do not trust the directory name alone. verify checks only native history, not recorded tickets in the work book.
To inspect the current situation first, use ordinary origin-world show: replace verify with show, remove --json, and do not add --at. Versions that support resident prompts display the author scene, choices, and "host entry" when the current author's rule is seated and answer choices are available; if no answer choices are available now, you can still inspect.

Only if verification matches and answer choices are currently available, try the copy in a seat. Reuse --world, --history, and rule order from the line above; replace histories for --root and each rule path with the corresponding absolute path in the copy, quoting paths that contain spaces. To use origin-world sit, replace verify with sit and remove --json; use a local interactive terminal for both input and output, and do not pass a work book argument.
Seating rechecks the current scene; use only the newly displayed choices. Press Enter to leave; only the confirmation code for that check submits; the action is written only to the selected history in the copy.
`, ruleFlags, world, history)
}

func writeCarryFile(path string, data []byte) error {
	return nativeio.WriteNewFile(path, data)
}
