package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"slices"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

var (
	errScopedTaskStale    = errors.New("The work scope or ledger head changed; no past tasks were returned. Check with --work-scope resident handoff using the original executable; do not claim again")
	errScopedTaskNotHeld  = errors.New("Could not verify a current unsubmitted claim in the same ordinary shared ledger; no past tasks were returned")
	errScopedTaskOptions  = errors.New("Use the past-task command from the original scoped resume receipt, then use the commands on the returned page to paginate or check the source")
	errScopedTaskOriginal = errors.New("Could not verify the source material for the selected completed task")
)

type scopedTaskOptions struct {
	by                oh.Actor
	claim, scopePin   oh.Ref
	digest, after, id string
}

func parseScopedTaskOptions(args []string) (scopedTaskOptions, error) {
	flags := flag.NewFlagSet("--work-scope tasks", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var o scopedTaskOptions
	flags.StringVar(&o.by.Name, "by", "", "")
	flags.StringVar(&o.by.Family, "family", "", "")
	claim := flags.String("claim", "", "")
	scopePin := flags.String("scope-pin", "", "")
	flags.StringVar(&o.digest, "at-digest", "", "")
	flags.StringVar(&o.after, "after", "", "")
	flags.StringVar(&o.id, "id", "", "")
	if validateResidentPickFlags(flags, args) != nil || parse(flags, args) != nil ||
		o.by.Name == "" || o.by.Family == "" || !rules.ValidRef(oh.Ref(*claim)) ||
		!rules.ValidRef(oh.Ref(*scopePin)) || !residentScopeAnchor.MatchString(o.digest) ||
		o.after != "" && o.id != "" {
		return scopedTaskOptions{}, errScopedTaskOptions
	}
	o.claim, o.scopePin = oh.Ref(*claim), oh.Ref(*scopePin)
	return o, nil
}

// The caller has checked this book, its material and the live claim. Use
// the read boundary, not the new-claim gate: a draining book may still have
// legitimate work in hand. The coordinates do not authenticate a seat.
func (v residentScopeVolume) scopedTaskCommand(scope *resident.WorkScope, row oh.Row) string {
	_, sharedErr := scope.SharedBook()
	_, continued := v.head.Continuation()
	if sharedErr != nil || continued || row.Claim == nil || row.ClaimRef == "" ||
		!resident.OrdinaryMaterialWork(v.head) {
		return ""
	}
	return v.cmd.residentProgramCommand() + " --work-scope tasks" +
		residentPickShellFlag("--by", row.Claim.By.Name) +
		residentPickShellFlag("--family", row.Claim.By.Family) +
		residentPickShellFlag("--claim", string(row.ClaimRef)) +
		residentPickShellFlag("--scope-pin", string(scope.ConfigFingerprint())) +
		residentPickShellFlag("--at-digest", v.head.Digest)
}

func settledScopedTask(row oh.Row) bool {
	return row.Claim == nil && (row.Status == oh.Passed || row.Status == oh.Failed)
}

type scopedTaskCard struct {
	taskPageCard
	OriginalCommand string `json:"openOriginalCommand"`
}

type scopedTaskPage struct {
	Tasks       []scopedTaskCard `json:"tasks"`
	NextCommand string           `json:"nextCommand,omitempty"`
}

type scopedTaskOriginal struct {
	Task         string `json:"task"`
	QuestionStep int    `json:"questionStep"`
	QuestionRef  oh.Ref `json:"questionRef"`
	OriginalRef  oh.Ref `json:"originalSha256"`
	Original     string `json:"original"`
}

func (cmd command) writeScopedTasks(ctx context.Context, head oh.Snapshot, o scopedTaskOptions, base string) error {
	if o.id != "" {
		row, err := lookup(head, o.id)
		if err != nil || !settledScopedTask(row) {
			return errScopedTaskOriginal
		}
		record, err := residentReferenceRecord(head, o.id, residentReferencePin{})
		if err != nil {
			return errScopedTaskOriginal
		}
		archive, err := resident.Open(cmd.dir)
		if err != nil {
			return errScopedTaskOriginal
		}
		// The scope's material check already verified the recorded original.
		// Raw, also used by resident extract, checks the exact UTF-8 bytes again; decoding
		// the JSON string preserves them, including a BOM and line endings.
		raw, err := archive.Raw(ctx, row.Question.Material)
		if err != nil {
			return errScopedTaskOriginal
		}
		return cmd.write(scopedTaskOriginal{
			Task: row.Task, QuestionStep: record.Step, QuestionRef: record.Ref,
			OriginalRef: row.Question.Material, Original: string(raw),
		})
	}

	rows := slices.DeleteFunc(head.Rows(), func(row oh.Row) bool { return !settledScopedTask(row) })
	page := buildTaskPage(rows, o.after)
	view := scopedTaskPage{Tasks: make([]scopedTaskCard, 0, len(page.Tasks))}
	for _, card := range page.Tasks {
		view.Tasks = append(view.Tasks, scopedTaskCard{card, base + residentPickShellFlag("--id", card.ID)})
	}
	if page.Next != "" {
		view.NextCommand = base + residentPickShellFlag("--after", page.Next)
	}
	return cmd.write(view)
}
