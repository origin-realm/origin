package main

import (
	"bufio"
	"context"
	"fmt"
	"io"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

const taskPeerDecisionUsage = "Decide with local paired rules: origin-world decide --root <ledger directory> --world <pair ID> --history <history name> --trusted-rule A.star --trusted-peer B.star --at <current step> --digest <full verified head digest>. Read the question first, then reply via stdin with one JSON line containing the current question. Choose only from A's current actions; do not combine with other modes."

func runTaskPeerDecisionCLI(ctx context.Context, seen selectedFlags, root, world, history, ruleFile, peerFile string, at *int, digest string, in io.Reader, out, errOut io.Writer) int {
	if at == nil || digest == "" || ruleFile == "" || !seen["history"] ||
		!seen.only("root", "world", "history", "trusted-rule", "trusted-peer", "at", "digest") {
		fmt.Fprintln(errOut, taskPeerDecisionUsage)
		return 1
	}
	ctx, cancel := context.WithTimeout(ctx, localDecisionTimeout)
	defer cancel()
	if err := runTaskPeerDecision(ctx, root, world, history, ruleFile, peerFile, *at, digest, in, out); err != nil {
		fmt.Fprintln(errOut, "decide:", escapeTaskTerminal(err.Error()))
		return 1
	}
	return 0
}

func runTaskPeerDecision(ctx context.Context, root, world, history, ruleFile, peerFile string, at int, digest string, in io.Reader, out io.Writer) error {
	host, err := loadTaskPeerHost(ruleFile, peerFile)
	if err != nil {
		return err
	}
	e := host.bind(root)
	if world != e.LocalTaskRuleID {
		return entry.Invalid("--world must be the full pair ID for the selected A and B, in that order")
	}

	reader := bufio.NewReaderSize(in, entry.LocalReplyLimit+2)
	receipt, err := e.DecideTaskPeerLocal(ctx, world, history, at, digest, func(public []byte) ([]byte, error) {
		reply, err := exchangeLocalDecision(ctx, reader, out, public)
		if err == nil && reader.Buffered() != 0 {
			return nil, entry.Invalid("This local paired-rules session accepts only the current one-line reply")
		}
		return reply, err
	})
	if err != nil || receipt.Step == 0 {
		return err
	}
	return writeTaskDecisionReceipt(out, receipt, nil)
}
