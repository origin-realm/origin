package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

type taskDecisionFlags struct {
	digest, forkFile                                        string
	action, data                                            string
	nextFiles                                               []string
	offer, residentOffer, adopt, inspectSource, inspectFork bool
	residentData                                            bool
	workRoot, question, ticket                              string
}

func (flags taskDecisionFlags) usingWorkVolume() bool {
	return flags.workRoot != "" || flags.question != "" || flags.ticket != ""
}

func runTaskDecision(ctx context.Context, root, world, history, ruleFile string, at *int, flags taskDecisionFlags, in io.Reader, out io.Writer) error {
	offering := flags.offer || flags.residentOffer
	if flags.residentData && (flags.inspectSource || flags.inspectFork ||
		!flags.residentOffer && (!flags.adopt || flags.workRoot == "" || flags.question == "" || flags.ticket == "")) {
		return entry.Invalid("--resident-data is only for --resident-offer or --adopt with explicitly selected --work-root, --question, and --ticket")
	}
	if flags.inspectFork {
		if at != nil || flags.inspectSource || offering || flags.adopt || flags.digest != "" ||
			flags.question != "" || flags.ticket != "" {
			return entry.Invalid("--inspect-fork accepts only an explicit child --history and optional --work-root, without --at")
		}
		host, err := loadResidentForkHost(root, flags.workRoot, ruleFile, flags.forkFile, flags.nextFiles)
		if err != nil {
			return err
		}
		e := host.bind(entry.Engine{Root: root})
		inspection, err := e.InspectLocalTaskFork(ctx, world, history, flags.workRoot, host.selectedSuccessorSource)
		if err != nil {
			return err
		}
		line, err := json.Marshal(inspection)
		if err != nil {
			return err
		}
		return writeDecisionLine(out, line)
	}
	if flags.inspectSource {
		if at == nil || *at < 1 || offering || flags.adopt || flags.digest != "" || flags.question != "" || flags.ticket != "" {
			return entry.Invalid("--inspect-source needs a committed --at and only an optional --work-root")
		}
	} else {
		if at == nil || flags.offer && flags.residentOffer || offering && flags.adopt || !offering && !flags.adopt && flags.digest == "" {
			return entry.Invalid("task-v1 needs --at, one mode, and a digest for a live choice")
		}
		if flags.usingWorkVolume() && (!flags.adopt || flags.workRoot == "" || flags.question == "" || flags.ticket == "") {
			return entry.Invalid("work-volume adoption needs --adopt, --work-root, --question and --ticket together")
		}
	}
	e, err := trustedWorldEngine(root, ruleFile, flags.forkFile, "", true, flags.nextFiles...)
	if err != nil {
		return err
	}
	if e.LocalTaskRuleID != world {
		return entry.Invalid("--world must be the full task-v1 ID of --trusted-rule")
	}
	if flags.inspectSource {
		inspection, err := e.InspectLocalTaskSource(ctx, world, history, *at, flags.workRoot)
		if err != nil {
			return err
		}
		line, err := json.Marshal(inspection)
		if err != nil {
			return err
		}
		return writeDecisionLine(out, line)
	}
	request := entry.LocalTaskDecision{At: *at, Digest: flags.digest}
	if flags.action != "" {
		request.Direct = &entry.LocalTaskChoice{Action: flags.action, Data: []byte(flags.data)}
		receipt, err := e.DecideTaskLocal(ctx, world, history, request, nil)
		if err != nil {
			return err
		}
		return writeTaskDecisionReceipt(out, receipt, nil)
	}
	if offering {
		request.Offer = func(q entry.ResidentSuggestionQuestion, line []byte) error {
			if flags.residentOffer {
				offer, err := entry.NewResidentOfferForData(q, flags.residentData)
				if err != nil {
					return err
				}
				line, err = json.Marshal(offer)
				if err != nil {
					return err
				}
			}
			return writeDecisionLine(out, line)
		}
		_, err := e.DecideTaskLocal(ctx, world, history, request, nil)
		return err
	}
	if !flags.adopt {
		_, err := e.DecideTaskLocal(ctx, world, history, request, func(public []byte) ([]byte, error) {
			return exchangeLocalDecision(ctx, in, out, public)
		})
		return err
	}
	var source *entry.ResidentSuggestionSource
	request.Adopt = func(offer entry.ResidentSuggestionQuestion) (entry.LocalTaskAdoption, error) {
		if flags.usingWorkVolume() {
			adoption, reviewed, err := entry.ReadResidentTaskAdoption(ctx, flags.workRoot, flags.question, flags.ticket, offer, flags.residentData)
			if err != nil {
				return entry.LocalTaskAdoption{}, err
			}
			source = &reviewed
			return adoption, nil
		}
		raw, err := exchangeLocalDecision(ctx, in, out, nil)
		if err != nil {
			return entry.LocalTaskAdoption{}, err
		}
		suggestion, err := entry.DecodeLocalSuggestion(raw)
		return entry.LocalTaskAdoption{Suggestion: suggestion}, err
	}
	receipt, err := e.DecideTaskLocal(ctx, world, history, request, nil)
	if err != nil {
		return err
	}
	return writeTaskDecisionReceipt(out, receipt, source)
}

func writeTaskDecisionReceipt(out io.Writer, receipt entry.LocalActionReceipt, source *entry.ResidentSuggestionSource) error {
	line, err := json.Marshal(struct {
		entry.LocalActionReceipt
		Source *entry.ResidentSuggestionSource `json:"source,omitempty"`
	}{receipt, source})
	if err != nil {
		return err
	}
	if err := writeDecisionLine(out, line); err != nil {
		return fmt.Errorf("Step %d was written, but its receipt was not delivered; use show --at %d to check. Do not submit again: %w", receipt.Step, receipt.Step, err)
	}
	return nil
}
