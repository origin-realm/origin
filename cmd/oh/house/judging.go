package house

// How the house asks the two judges. Both always run. Either one not finishing
// is neither acceptance nor refusal; two finished but different replies stop
// the run.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/lab00/counter"
)

// Tests replace these to break one judge.
var ledgerJudge, secondJudge = counter.LedgerJudge, counter.SecondJudge

var errRefused = errors.New("the judge rejected the certificate")

type disagreement struct{ first, second []byte }

func (d *disagreement) Error() string {
	return fmt.Sprintf("the judges disagreed; the entire run stopped: %s | %s", d.first, d.second)
}

// judgeBoth returns the one line both judges gave, with ErrRejected when it is
// a refusal. A judge that fails to run is an error, not a refusal.
func judgeBoth(ctx context.Context, certificate []byte) ([]byte, error) {
	first, errFirst := ledgerJudge(certificate)
	second, errSecond := secondJudge(ctx, certificate)
	// An unfinished judge leaves here too, whatever the other one said.
	for _, err := range []error{errFirst, errSecond} {
		if err != nil && !errors.Is(err, counter.ErrRejected) {
			return nil, fmt.Errorf("could not run the judge: %w", err)
		}
	}
	if !bytes.Equal(first, second) {
		return nil, &disagreement{first, second}
	}
	return first, errFirst
}

// settlesStage applies the ledger gate to a line the judges already gave.
func settlesStage(m counterMachine, stage string, certificate, line []byte, judged error) bool {
	_, err := counter.Gate(m.Machine, stage, func([]byte) ([]byte, error) { return line, judged })(certificate)
	return err == nil
}

// judge returns the judges' line and nil if it settles the stage, errRefused if
// both finished and it does not, and counter.ErrUnfinished after the second
// unfinished answer for the same bytes (the journal counts, so there is never a
// third call, also not after a crash).
func (h *host) judge(ctx context.Context, m counterMachine, stage string, certificate []byte) (string, error) {
	ref, tries := bridge.DigestBytes(certificate), 0
	for _, e := range h.log.rows {
		if e.Kind == "judging-incomplete" && e.Ref == ref {
			tries++
		}
	}
	for ; tries < 2; tries++ {
		line, err := judgeBoth(ctx, certificate)
		var differ *disagreement
		switch {
		case errors.Is(err, counter.ErrUnfinished):
			if err := h.log.add(event{Kind: "judging-incomplete", Task: m.Num, Ref: ref}); err != nil {
				return "", err
			}
			continue
		case errors.As(err, &differ):
			kept, putErr := h.lib.put(ctx, certificate)
			if putErr != nil {
				return "", errors.Join(err, putErr)
			}
			return "", errors.Join(err, h.log.add(event{Kind: "judge-disagreement", Task: m.Num, Ref: kept, Reason: err.Error()}))
		case err != nil && !errors.Is(err, counter.ErrRejected):
			return "", err
		case !settlesStage(m, stage, certificate, line, err):
			return string(line), errRefused
		}
		return string(line), nil
	}
	return "", counter.ErrUnfinished
}

// stillDisagree keeps a stopped run stopped until the judges agree on every
// certificate they ever differed on.
func (h *host) stillDisagree(ctx context.Context) error {
	for _, e := range kinds(h.log.rows, "judge-disagreement") {
		var certificate []byte
		if err := h.lib.get(ctx, e.Ref, &certificate); err != nil {
			return err
		}
		if _, err := judgeBoth(ctx, certificate); err != nil && !errors.Is(err, counter.ErrRejected) {
			return err
		}
	}
	return nil
}

// A stopped ledger row is left as it is: not passed, not written off.
func (h *host) stopped(id string) bool {
	return slices.ContainsFunc(h.log.rows, func(e event) bool { return e.Kind == "judge-paused" && e.Task == id })
}

func (h *host) stopRow(id string) error {
	if h.stopped(id) {
		return nil
	}
	fmt.Fprintf(h.output, "paused %s: the judges did not finish in two attempts; not counted as accepted or rejected\n", id)
	return h.log.add(event{Kind: "judge-paused", Task: id})
}
