package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

const localDecisionSeatUsage = `Resume a local seat: origin-world decide-seat --root <absolute original ledger directory> --world <built-in world> --history <original history> --seat <original seat version> --turns <positive integer> --within <duration, e.g. 2m> [--allow-trial | --personal-memory] [--resident-notice]. For a sensory seat where you manage the ledger and answer directly, add --personal-memory to use ? to review this run's footprints.`

func runLocalDecisionSeat(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) int {
	if len(args) > 0 && args[0] == "--private-shift" {
		return runPrivateShift(ctx, args[1:], out, errOut)
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(errOut, privateShiftUsage)
		fmt.Fprintln(errOut, localDecisionSeatUsage)
		fmt.Fprintln(errOut, `Local sensory-cell seat only (--seat sensory-cell/v1): With --allow-trial enabled by the host and another normal turn remaining in this run (the seat must start with at least --turns 2), an offer to ask for comparison may be shown. If offered, you may ask as shown; this does not grant trial permission. Existing small trials remain available separately.`)
		fmt.Fprintln(errOut, `For example, choose --seat sensory-cell/v1 for sensory; choose --seat catchment-keeper/v1 for water catchment. The original ledger must already exist; seats linked to a model are not accepted.`)
		fmt.Fprintln(errOut, `Line-delimited UTF-8 JSON: send {"turn":"…","question":{…}}; only the corresponding {"turn":"…","reply":{…}} is accepted. After the original ledger is verified, the response is {"recorded":"…"}, which means only that the reply was recorded, not that the action was approved; world feedback comes only in the original seat's next question.`)
		fmt.Fprintln(errOut, `After the host adds --allow-trial, a single small trial may use the format shown in optional_trial on the original question; hypothetical_next is a hypothetical next question, not a receipt. The trial stays in the host's private scope, is not written to the original ledger, and uses no turns or extra time; a direct reply to the original question number is still required.`)
		fmt.Fprintln(errOut, `If the host and resident have agreed to receive one public notice, add --resident-notice. Before the first live question, an extra seat_notice line explains that you may explicitly choose to leave by sending {"turn":"…","leave":true} with the same question number; without the flag, no notice is sent and leave is not accepted. Neither option changes the live-question or live-reply format.`)
		fmt.Fprintln(errOut, `A resident's leave is confirmed only when they receive a complete left line with the matching turn number; it is not a ledger result. Previously recorded replies are not withdrawn; closing stdin only disconnects and does not confirm leave. When the host confirms writing the leave line, the process exits 2; a timeout or cancellation may still result in exit 1. If the resident has received a complete left line with the matching turn number, the exit code does not override it.`)
		fmt.Fprintln(errOut, `The host gives the resident only an independent question-and-reply stream, not the ledger, process arguments, stderr, shell, or a combined terminal. Turn numbers pair messages; they are not identity or authorization.`)
		fmt.Fprintln(errOut, `After the deadline, Ctrl+C, or EOF is read, no new reply is admitted; writes already admitted are not rolled back. After a stream disconnects, the host must explicitly select the original ledger again; do not resubmit an old reply. Without a next question, there is no additional world ruling.`)
		fmt.Fprintln(errOut, `Input, output, and diagnostics for the personal console must all use the local terminal; it cannot be combined with --allow-trial. ? N returns to question N seen in this run, separating what was known at the time from what came later; nothing is saved separately.`)
		return 0
	}
	flags := flag.NewFlagSet("decide-seat", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	root := flags.String("root", "", "")
	world := flags.String("world", "", "")
	history := flags.String("history", "", "")
	binding := flags.String("seat", "", "")
	turns := flags.Int("turns", 0, "")
	within := flags.Duration("within", 0, "")
	residentNotice := flags.Bool("resident-notice", false, "")
	personalMemory := flags.Bool("personal-memory", false, "")
	var allowTrial bool
	flags.BoolFunc("allow-trial", "", func(value string) error {
		if value != "true" {
			return entry.Invalid(`--allow-trial must be explicitly enabled`)
		}
		allowTrial = true
		return nil
	})
	if _, err := parseWorldCLIFlags(flags, args, false); err != nil || *root == "" || *world == "" ||
		*history == "" || *binding == "" || *turns < 1 || *within <= 0 {
		fmt.Fprintln(errOut, localDecisionSeatUsage)
		return 1
	}
	if *personalMemory && (allowTrial || *world != "sensory" || *binding != "sensory-cell/v1" ||
		!personalSeatTerminals(in, out, errOut)) {
		fmt.Fprintln(errOut, `decide-seat: --personal-memory is for a standard sensory seat answered directly by its resident only; input, output, and diagnostics must use the local terminal; do not add --allow-trial.`)
		return 1
	}
	ctx, cancel := context.WithTimeout(ctx, *within)
	defer cancel()
	e := installedWorldEngine(*root, entry.Residences{})
	mode := localDecisionSeatMode{allowTrial: allowTrial, residentNotice: *residentNotice, personalMemory: *personalMemory}
	return mode.run(ctx, e, *world, *history, *binding, *turns, in, out, errOut)
}

type localDecisionSeatMode struct {
	allowTrial, residentNotice, personalMemory bool
}

// The CLI resolves flags and (for personal memory) checks all three terminals
// before dispatch. The two presentation options keep their own wire contracts.
func (mode localDecisionSeatMode) run(ctx context.Context, e entry.Engine, world, history, binding string, turns int,
	in io.Reader, out, errOut io.Writer) int {
	run := e.RunLocalDecisionSeat
	send := func(body []byte) error { return writeDecisionLine(out, body) }
	if mode.personalMemory {
		if ctx.Err() != nil {
			return 1
		}
		const guide = `Personal console for this run: ? shows footprints; ? N uses question number N seen in this run, separating what was known then from what came later. A direct reply must preserve the complete original line for that turn.`
		leave := `--resident-notice was not selected for this run; leave is not accepted.`
		if mode.residentNotice {
			leave = `--resident-notice was also selected for this run; you may send a complete leave line with the matching turn number as described.`
		}
		if _, err := fmt.Fprintln(errOut, guide+leave); err != nil {
			return 1
		}
		front := newPersonalSeatFront(ctx, in, out, errOut, mode.residentNotice)
		defer front.finish()
		in, send = front, front.send
	}
	if mode.residentNotice {
		run = e.RunLocalDecisionSeatWithNotice
	}
	if err := run(ctx, world, history, binding, turns, mode.allowTrial, in, send); err != nil {
		if err == entry.ErrLocalDecisionSeatLeft {
			return 2
		}
		if !mode.personalMemory || ctx.Err() == nil {
			fmt.Fprintln(errOut, "decide-seat:", err)
		}
		return 1
	}
	return 0
}
