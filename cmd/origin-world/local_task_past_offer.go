package main

import (
	"context"
	"encoding/json"
	"io"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

const pastTaskOfferRejected = "decide: Could not reconstruct the old question from the selected history; nothing was written. Use decide --help to see the --past-offer requirements."

const pastTaskOfferUsage = "Old question (local task-v1, read-only): origin-world decide --past-offer --at 3 --root <ledger-directory> --world <world-ID> --history <history-at-that-time> --trusted-rule <root-law.star>\n" +
	"Explicitly select --trusted-fork and --trusted-next in chain order as required to verify the full history. --at N is the next question after step N has completed (including any rule change at that point); step 0 is allowed, N must be earlier than the verified ledger head, and an inherited section of a child branch is not used.\n" +
	"This is the original three-key item reconstructed from the history today; it does not prove that the question was asked or delivered at the time, or that anyone consented. A late reconstruction can only be a new proposal today; it will not automatically open a question, take an action, grant trust, or approve anything."

// Reserve the standalone spelling even when flag.Parse swallowed it as a
// preceding flag's value. Otherwise a malformed past request could reach a
// live mode. Explicit values such as --root=--past-offer are not reserved.
func pastTaskOfferTokens(args []string) int {
	count := 0
	for _, arg := range args {
		name, _, _ := strings.Cut(arg, "=")
		if name == "--past-offer" || name == "-past-offer" {
			count++
		}
	}
	return count
}

func pastTaskOfferSelection(seen selectedFlags) bool {
	return seen["root"] && seen["world"] && seen["history"] && seen["trusted-rule"] &&
		seen.only("past-offer", "root", "world", "history", "trusted-rule", "trusted-fork", "trusted-next", "at")
}

func writePastTaskOffer(ctx context.Context, root, world, history, ruleFile string, at int, task taskDecisionFlags, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, localDecisionTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	if !strings.HasPrefix(world, "task-") {
		return entry.Invalid("Old-question inspection is only for an explicitly selected task-v1 world")
	}
	e, err := trustedWorldEngine(root, ruleFile, task.forkFile, "", true, task.nextFiles...)
	if err != nil {
		return err
	}
	offer, err := e.PastResidentTaskOffer(ctx, world, history, at)
	if err != nil {
		return err
	}
	line, err := json.Marshal(offer)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return writeDecisionLine(out, line)
}
