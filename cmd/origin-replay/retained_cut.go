package main

import (
	"errors"
	"flag"
	"fmt"
	"strconv"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

// Prefix and terminal expectations use the same cut syntax, but compare
// different spans of the successfully replayed history.
type prefixExpectation terminalExpectation

type retainedCutArgs struct {
	prefix, retain           string
	prefixCount, retainCount int
}

func bindRetainedCutFlags(gate *flag.FlagSet) *retainedCutArgs {
	args := new(retainedCutArgs)
	// As with -expect-terminal, validate after parsing so flag does not echo
	// a rejected value supplied by the caller.
	gate.Func("expect-prefix", "expected cut of the initial deeds", func(value string) error {
		args.prefix, args.prefixCount = value, args.prefixCount+1
		return nil
	})
	gate.BoolFunc("retain-cut", "report a cut of the successfully replayed history", func(value string) error {
		args.retain, args.retainCount = value, args.retainCount+1
		return nil
	})
	return args
}

func (args retainedCutArgs) parse(options *verifyOptions) error {
	switch args.prefixCount {
	case 0:
	case 1:
		if options.terminal != nil {
			return errors.New("-expect-prefix and -expect-terminal cannot be used together")
		}
		cut, err := parseTerminalExpectation(args.prefix)
		if err != nil {
			return errors.New("expected prefix must be a positive decimal deed count followed by @sha256: and 64 lowercase hexadecimal digits")
		}
		options.prefix = (*prefixExpectation)(cut)
	default:
		return errors.New("supply the expected prefix once")
	}

	switch args.retainCount {
	case 0:
	case 1:
		retain, err := strconv.ParseBool(args.retain)
		if err != nil {
			return errors.New("-retain-cut requires a boolean value when one is supplied")
		}
		options.retainCut = retain
	default:
		return errors.New("supply -retain-cut once")
	}
	return nil
}

const (
	prefixMatched         = "matched"
	prefixTooShort        = "deed_count_shortfall"
	prefixHistoryMismatch = "history_hash_mismatch"
)

type prefixComparison struct {
	Status string `json:"status"`
}

// retainCut operates only on the detached history after the entire replay
// has verified. On an expectation mismatch it publishes no new cut.
func (r *verificationReport) retainCut(raised *chronos.Ledger, expected *prefixExpectation) error {
	if terminal := r.TerminalExpectation; terminal != nil {
		if terminal.Status == terminalMatched {
			r.RetainedCut = formatRetainedCut(r.Deeds, terminal.HistorySHA256)
		}
		return nil
	}

	count := r.Deeds
	if expected != nil {
		count = expected.deeds
		if r.Deeds < count {
			r.PrefixExpectation = &prefixComparison{Status: prefixTooShort}
			return nil
		}
	}
	deeds := raised.Deeds()
	seal, err := spec.CanonicalDigest(deeds[:count])
	if err != nil {
		return errors.New("cannot seal the replayed history for the retained cut")
	}
	if expected != nil {
		if seal != expected.historyHash {
			r.PrefixExpectation = &prefixComparison{Status: prefixHistoryMismatch}
			return nil
		}
		r.PrefixExpectation = &prefixComparison{Status: prefixMatched}
	}
	if count < r.Deeds {
		seal, err = spec.CanonicalDigest(deeds)
		if err != nil {
			return errors.New("cannot seal the replayed history for the retained cut")
		}
	}
	r.RetainedCut = formatRetainedCut(r.Deeds, seal)
	return nil
}

func formatRetainedCut(deeds int, seal spec.Hash) string {
	return fmt.Sprintf("%d@%s", deeds, seal)
}
