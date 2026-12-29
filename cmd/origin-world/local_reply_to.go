package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

const localReplyToUsage = `To the person answering: use only the original, authorized public/ that matches the question received; if you are not authorized to use that original reply location, stop and do not guess which location to use. If you agreed with the host to verify the reply, submit directly with origin-world decide --reply-to <authorized absolute public directory> --stub <absolute path to a new file in an existing private directory outside the handoff directory that you choose>. The first stub file must not exist; do not create an empty file first. Reopen with the same stub only to check, not to resubmit. The host may explicitly add --reply-receipt to the original --receive.` + localPriorForwardGuide

func runLocalReplyTo(ctx context.Context, drop, stub string, prior bool, in io.Reader, out, errOut io.Writer) int {
	ctx, cancel := context.WithTimeout(ctx, localDecisionTimeout)
	defer cancel()
	var result entry.LocalReplyResult
	var err error
	if prior {
		result, err = runLocalReplyPrior(ctx, drop, stub, in, out, errOut)
	} else {
		result, err = entry.ReplyToLocalHandoff(ctx, drop, stub, func(question []byte) ([]byte, error) {
			return exchangeLocalDecision(ctx, in, out, question)
		})
	}
	if err != nil {
		return finishLocalDecision(errOut, err, false, entry.LocalDecisionOutcome{})
	}
	if result.Kind == "" {
		return 0 // The optional exchange already emitted its own distinct card.
	}
	wire, err := json.Marshal(result)
	if err == nil {
		err = writeDecisionLine(out, wire)
	}
	if err != nil {
		return finishLocalDecision(errOut, err, false, entry.LocalDecisionOutcome{})
	}
	notice := result.Notice
	if notice == "" {
		notice = localReplyNotice(result.Status)
	}
	fmt.Fprintln(errOut, notice)
	return 0
}

func localReplyNotice(status string) string {
	switch status {
	case "awaiting_receipt":
		return `The reply and verification request are in the same location; no ledger receipt yet. Use the same stub to check only; do not resubmit.`
	case "private_decision_sealed":
		return "The host verified your private decision. This is not a public step or evidence about any other decision. Do not resubmit."
	case "recorded_now":
		return `The host previously verified receipt: the original reply corresponding to this request added one step; this does not prove the physical reply file or its author.`
	case "prior_reply_match":
		return `At cold check, the original step was already present and the action matches the reply digest; this does not determine whether another delivery was accepted.`
	case "prior_action_match":
		return `At cold check, the original step was already present; only the action can be verified as matching. The reply text is not verified, and whether another delivery was accepted is undetermined.`
	case "rejected":
		return `This reply did not pass submission-format or option checks; this is not a rejection of an action already resolved by the world.`
	case "expired":
		return `At cold check, the original target step has already passed; the original-step reply text was not verified, and whether another delivery was accepted is undetermined.`
	case "mismatch":
		return `This question's reply binding or original-step evidence does not match; the bytes of the original reply may differ even for the same action. Not resubmitted.`
	default:
		return `No verifiable receipt; whether it was recorded is unknown. Do not resubmit.`
	}
}

const localPriorForwardGuide = `For a normal reply, submit directly; do not add --prior, and there is no need to run the command first. Only if you voluntarily want the previous question, use the same --reply-to … --stub … with --prior before your first reply, then choose for yourself as prompted. Retrieving only the previous question does not require agreeing with the host to verify a reply, and you need not wait for the previous question before answering. If you are the original holder authorized to voluntarily leave this question, the leave command is in origin-world decide --help.`
const localReplyRecipientGuide = `For the answerer: use only the authorized original public/ that matches the question received; if you do not have permission to use that original reply location, stop rather than guess. If you agreed with the host to verify the reply, submit directly with origin-world decide --reply-to <authorized absolute public directory> --stub <absolute path to a new file in an existing private directory outside the handoff directory that you choose>. The first stub file must not exist; do not create an empty file first. Later, use the same command and original stub only to check, not to resubmit. To submit without verification, you can also hand it over: create a temporary file in the authorized public/, write one single-line UTF-8 JSON object (body <=%d bytes), close it, then atomically rename it in the original directory to decision.json without overwriting; if the target already exists, stop.` + localPriorForwardGuide
const localPriorDeliveryGuide = `When forwarding an approved adjacent previous question, first give the original seat the chance to leave it voluntarily with --defer --handoff OLD --allow-leave-question; after the original seat has left it, repeat twice using the same original location and current step with --prior-question-from OLD --prior-question-to NEW --to-reply (OLD and NEW are original handoff directories selected only by the host). The person answering the current question explicitly claims it themselves; the host does not need to transcribe it.`
const localPriorLeaveGuide = `Original holder: only if question-ref is present in your authorized public/ and you want to leave it, first change to your authorized original public/ in PowerShell and confirm the current location, then enter exactly: $p=(Get-Location).Path; $r=[IO.File]::ReadAllText((Join-Path $p 'question-ref')).TrimEnd([char]10); if ($r -cnotmatch '\A[0-9a-f]{64}\z') { throw 'Invalid question reference' }; $d=Join-Path $p ([guid]::NewGuid().ToString('N')+'.tmp'); [IO.File]::Copy((Join-Path $p 'question.json'),$d); [IO.File]::Move($d,(Join-Path $p ('leave-'+$r+'.json')))`

func writeLocalPriorDelivery(ctx context.Context, e entry.Engine, world, history string, at int, from, to string, take bool, out, errOut io.Writer) error {
	result, err := e.DeliverLocalDecisionPriorQuestion(ctx, world, history, at, from, to, take)
	if err != nil {
		return err
	}
	wire, err := json.Marshal(result)
	if err != nil {
		return err
	}
	if err := writeDecisionLine(out, wire); err != nil {
		return err
	}
	switch result.Status {
	case "available":
		fmt.Fprintln(errOut, `A notice with no reply body is in this question's original public/. Pass the authorized original public/ and the next complete line to the person answering this question; do not pass the host directory or a fingerprint. After the person explicitly claims this question, the host repeats the same --to-reply command.`)
		fmt.Fprintf(errOut, localReplyRecipientGuide+"\n", entry.LocalReplyLimit)
	case "provided":
		fmt.Fprintln(errOut, `The previous question was delivered to the original public/; this does not mean it was read. A person who explicitly claimed this current question and has not yet replied may view the previous question with the same --reply-to … --stub … --prior used when claiming it. For a normal reply, omit --prior.`)
	case "prior_with_reply_occupied":
		fmt.Fprintln(errOut, `Only verified that the original location has both a matching previous-question sidecar and a reply or verification placeholder; ordering is not determined. --prior can no longer retrieve the previous question; use the original stub only to check the receipt.`)
	}
	return nil
}

func runLocalReplyPrior(ctx context.Context, drop, stub string, in io.Reader, out, errOut io.Writer) (entry.LocalReplyResult, error) {
	const back = `You can answer the current question as usual without --prior; there is no need to wait for the previous question.`
	chosen := false
	result, err := entry.ReplyToLocalHandoffPrior(ctx, drop, stub, func(card entry.LocalDecisionPriorQuestion) (string, error) {
		wire, err := json.Marshal(card)
		if err != nil {
			return "", err
		}
		if err := writeDecisionLine(out, wire); err != nil {
			return "", err
		}
		switch card.Status {
		case "provided":
			fmt.Fprintln(errOut, `This is the voluntarily left original text of the previous question, not the current question or a recommendation.`+back)
			return "", nil
		case "awaiting_prior":
			fmt.Fprintln(errOut, `The current-question location has an explicit claim, but no verifiable previous question is available yet; run the same command to check again.`+back)
			return "", nil
		}
		if _, err := fmt.Fprintln(errOut, `If you want to claim it, enter the next line exactly; an empty line or end of input means you do not claim it.`+back+"\ntake-prior-question "+card.Ref); err != nil {
			return "", err
		}
		pick, err := localDecisionIO(ctx, func() ([]byte, error) {
			return readLocalPriorPick(in)
		})
		chosen = err == nil && len(pick) != 0
		return string(pick), err
	})
	if err == nil && chosen {
		fmt.Fprintln(errOut, `An explicit claim was written to the current question's original reply location along with a separate private retrieval receipt; the previous question was not retrieved. Once the host has delivered it, use the same --reply-to, --stub, and --prior to view it.`+back)
	} else if err != nil {
		fmt.Fprintln(errOut, back)
	}
	return result, err
}

func readLocalPriorPick(in io.Reader) ([]byte, error) {
	reader := bufio.NewReaderSize(in, 256)
	line, err := reader.ReadSlice('\n')
	if errors.Is(err, io.EOF) && len(line) == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New(`Did not receive a complete claim command; nothing was claimed`)
	}
	action := strings.TrimSuffix(string(line[:len(line)-1]), "\r")
	if action == "" {
		return nil, nil
	}
	ref, ok := strings.CutPrefix(action, "take-prior-question ")
	if !ok || len(ref) != 64 {
		return nil, errors.New(`Accepts only the full-line claim command shown in the prompt; nothing was claimed`)
	}
	return []byte(ref), nil
}
