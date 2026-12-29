package house

// Tally reads finished 0x00 volumes without modifying them.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/origin-realm/origin/lab00/counter"
	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
	"github.com/origin-realm/origin/worldpack/oh"
)

func split(list string) []string {
	var out []string
	for _, part := range strings.Split(list, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

type tallyWake struct {
	cost   int64
	judged string // the machine this wake settled, if it did
}

type arm struct {
	name       string
	wakes      []tallyWake
	cost, held int64
	unknown    int
	judged     int
	counted    map[string]bool // machines already scored: one question, one point
}

func tally(ctx context.Context, group, solo []string, output io.Writer) error {
	arms := []*arm{{name: "group"}, {name: "solo"}}
	for i, dirs := range [][]string{group, solo} {
		for _, dir := range dirs {
			if err := arms[i].add(ctx, dir, output); err != nil {
				return fmt.Errorf("%s: %w", dir, err)
			}
		}
	}
	for _, a := range arms {
		fmt.Fprintf(output, "%s: proved %d, wakes %d, spent %s, held %s\n", a.name, a.judged, len(a.wakes), dollars(a.cost), dollars(a.held))
	}
	if len(group) == 0 || len(solo) == 0 {
		fmt.Fprintln(output, "Only one arm is present; no comparison.")
		return nil
	}
	if arms[0].unknown+arms[1].unknown != 0 {
		fmt.Fprintf(output, "Spending is not settled (%d unknown charges); no verdict.\n", arms[0].unknown+arms[1].unknown)
		return nil
	}
	limit := min(arms[0].cost, arms[1].cost)
	first, second := arms[0].within(limit), arms[1].within(limit)
	only := func(a, b []string) (n int) {
		for _, m := range a {
			if !slices.Contains(b, m) {
				n++
			}
		}
		return n
	}
	g, s := only(first, second), only(second, first)
	verdict := "no difference detected"
	if g >= 5 && s == 0 || g >= 7 && s <= 1 || g >= 9 && s <= 2 {
		verdict = "group outperformed solo"
	}
	fmt.Fprintf(output, "At equal spend up to %s: group proved %d, solo proved %d; group only: %d, solo only: %d; %s\n",
		dollars(limit), len(first), len(second), g, s, verdict)
	return nil
}

// within lists the machines settled by the longest prefix of whole wakes that
// costs no more than the limit.
func (a *arm) within(limit int64) []string {
	var sum int64
	var out []string
	for _, w := range a.wakes {
		if sum += w.cost; sum > limit {
			break
		}
		if w.judged != "" {
			out = append(out, w.judged)
		}
	}
	return out
}

func (a *arm) add(ctx context.Context, dir string, output io.Writer) error {
	log, err := readJournal(dir, false)
	if err != nil {
		return err
	}
	if len(log.rows) == 0 || log.rows[0].Kind != "volume" {
		return fmt.Errorf("not a resident volume")
	}
	lib, err := openLibrary(dir, false)
	if err != nil {
		return err
	}
	h := &host{lib: lib, log: log}
	if err := lib.get(ctx, log.rows[0].Ref, &h.config); err != nil {
		return err
	}
	if h.config.Counter == nil || h.config.Solo != (a.name == "solo") {
		return fmt.Errorf("not a counter volume for the %s arm", a.name)
	}
	h.ledger = oh.NewLedger(filepath.Join(dir, "acceptance"), counterChecks(h.config.Counter))
	if h.view, err = h.ledger.Replay(); err != nil {
		return fmt.Errorf("ledger replay failed: %w", err)
	}
	meter, err := seatbudget.OpenMeter(filepath.Join(dir, "budget"), "1")
	if err != nil {
		return err
	}
	paid, err := meter.Totals()
	if err != nil {
		return err
	}
	a.cost += paid.SettledNanoUSD
	a.held += paid.HeldNanoUSD
	a.unknown += int(paid.Unknown)

	money := map[int]int64{}
	machineOf := map[int]string{}
	var order []int
	for _, e := range log.rows {
		switch e.Kind {
		case "wake":
			machineOf[e.Wake] = e.Task
			order = append(order, e.Wake)
		case "settled":
			money[e.Wake] += e.Paid
		case "unknown":
			money[e.Wake] += e.Hold
		case "judge-paused":
			fmt.Fprintf(output, "Note %s: %s paused after two unfinished judging attempts (neither accepted nor rejected)\n", dir, e.Task)
		}
	}
	rows := h.rows()
	settledBy := map[string]int{} // machine number to the wake that settled it
	for _, m := range h.config.Counter {
		var cost int64
		for wake, num := range machineOf {
			if num == m.Num {
				cost += money[wake]
			}
		}
		failed := 0
		for _, record := range h.view.Log {
			if record.Entry.Waste != nil && (record.Entry.Task == m.rule() || record.Entry.Task == m.done()) {
				failed++
			}
		}
		b, err := h.board(ctx, m.Num, log.rows)
		if err != nil {
			return err
		}
		result, relay := "not proved", "-"
		if row := rows[m.done()]; row.Status == oh.Passed {
			won := 0
			for _, e := range log.rows {
				if e.Kind == "full-certificate" && e.Task == m.Num {
					won = e.Line
				}
			}
			if won == 0 {
				return fmt.Errorf("machine %s was proved but has no full-certificate record", m.Num)
			}
			event := log.rows[won-1]
			result = fmt.Sprintf("proved (%s, wake %d)", event.Who, event.Wake)
			if a.counted[m.Machine] {
				result += ", machine already counted"
			} else {
				if a.counted == nil {
					a.counted = map[string]bool{}
				}
				a.counted[m.Machine], settledBy[m.Num] = true, event.Wake
				a.judged++
			}
			if !h.config.Solo {
				if relay, err = h.relayed(ctx, m, won); err != nil {
					return err
				}
			}
		}
		fmt.Fprintf(output, "%s\t%s\tmachine %s\t%s\tspend %s\tunsuccessful wakes %d\tboard rules %d\trelay %s\n",
			a.name, filepath.Base(dir), m.Num, result, dollars(cost), failed, len(b.rules), relay)
	}
	for _, wake := range order {
		w := tallyWake{cost: money[wake]}
		if num := machineOf[wake]; settledBy[num] == wake {
			i := slices.IndexFunc(h.config.Counter, func(m counterMachine) bool { return m.Num == num })
			w.judged = h.config.Counter[i].Machine
		}
		a.wakes = append(a.wakes, w)
	}
	return nil
}

// relayed removes what other households wrote and proves the winner's own lines
// again under the same time limit. Only if that fails was it a relay.
func (h *host) relayed(ctx context.Context, m counterMachine, won int) (string, error) {
	event := h.log.rows[won-1]
	var final winning
	if err := h.lib.get(ctx, event.Ref, &final); err != nil {
		return "", err
	}
	var families, mine, others []string
	for _, e := range h.log.rows[:won-1] {
		if e.Kind != "rule" || e.Task != m.Num {
			continue
		}
		var r boardRule
		if err := h.lib.get(ctx, e.Ref, &r); err != nil {
			return "", err
		}
		for _, f := range r.Families {
			if !slices.Contains(families, f) {
				families = append(families, f)
			}
		}
		if e.Who == event.Who {
			mine = append(mine, r.Line)
		} else {
			others = append(others, r.Line)
		}
	}
	if len(others) == 0 {
		return "no (no rule from another resident)", nil
	}
	raw, err := json.Marshal(proofRequest{Machine: m.Machine, Known: families,
		Lines: append(mine, final.Lines...), Without: others, Lenient: true})
	if err != nil {
		return "", err
	}
	out, err := counter.Prove(ctx, raw)
	if err != nil {
		return "yes", nil // It no longer proves within the limit.
	}
	var proof proofReply
	if err := json.Unmarshal(out, &proof); err != nil {
		return "", err
	}
	if proof.Certificate != nil {
		alone, err := json.Marshal(proof.Certificate)
		if err != nil {
			return "", err
		}
		line, err := judgeBoth(ctx, alone)
		if errors.Is(err, counter.ErrUnfinished) {
			line, err = judgeBoth(ctx, alone)
		}
		switch {
		case errors.Is(err, counter.ErrUnfinished):
			return "judging incomplete", nil
		case err != nil && !errors.Is(err, counter.ErrRejected):
			return "", err
		case settlesStage(m, counter.StageDone, alone, line, err):
			return "no (still provable without the other resident’s rules)", nil
		}
	}
	return "yes", nil
}
