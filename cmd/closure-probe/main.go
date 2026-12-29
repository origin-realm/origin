// Command closure-probe executes the complete Basalt Cove closure as an
// executable witness: the same true run the integration tests prove, driven
// from the command line. It fails closed — a divergence from the golden
// history, a replay mismatch, an unsealed envelope, or a rootless fact ends
// the command with a non-zero exit.
//
// The probe carries no model, no planner, and no direct state access. Its
// attempts are the declared probe table; the world's laws answer them; the
// golden hashes judge the world.
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/origin-realm/origin/genesis"

	basaltcove "github.com/origin-realm/origin/kosmos/aions/basalt-cove"
)

func main() {
	aionPath := flag.String("aion", "kosmos/aions/basalt-cove/aion.json",
		"path to the Basalt Cove scripture")
	tier4 := flag.Bool("tier4", false,
		"run the tier-4 counterfactual standing instead of tier-7")
	admitted := flag.Bool("admit", false,
		"enter through the boundary edict with the probe's own admission envelope")
	verbose := flag.Bool("verbose", false, "print every carved deed")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: closure-probe [-aion <path>] [-tier4] [-admit] [-verbose]")
		fmt.Fprintln(os.Stderr)
		fmt.Fprintln(os.Stderr, "Runs the complete Basalt Cove closure for one declared standing, checks")
		fmt.Fprintln(os.Stderr, "it against the golden history, verifies it by replay, and seals its")
		fmt.Fprintln(os.Stderr, "transit envelope. Any divergence exits non-zero.")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}

	witness, err := run(*aionPath, *tier4, *admitted)
	if err != nil {
		fmt.Fprintf(os.Stderr, "closure-probe: %v\n", err)
		os.Exit(1)
	}
	witness.report(os.Stdout, *verbose)
}

// run summons the aion and drives one closure end to end, collecting every
// fact the witness will report.
func run(aionPath string, tier4, admitted bool) (*witness, error) {
	realm, err := summon(aionPath)
	if err != nil {
		return nil, err
	}

	witness := &witness{
		scripture: aionPath, tier4: tier4, admitted: admitted,
		aion: realm.Realm().Identity.AionID, contentHash: realm.ContentHash(),
	}
	if admitted {
		if err := witness.runAdmitted(realm); err != nil {
			return nil, err
		}
	} else {
		if err := witness.runDeclared(realm); err != nil {
			return nil, err
		}
	}
	if err := witness.checkGolden(); err != nil {
		return nil, err
	}
	if err := witness.verifyReplay(aionPath); err != nil {
		return nil, err
	}
	if err := witness.closeEnvelope(); err != nil {
		return nil, err
	}
	if err := witness.checkGoldenEnvelope(); err != nil {
		return nil, err
	}
	if err := witness.traceFacts(); err != nil {
		return nil, err
	}
	return witness, nil
}

// summon raises one sealed Basalt Cove realm from its scripture.
func summon(aionPath string) (realm *genesis.SummonedRealm, err error) {
	scripture, err := os.ReadFile(aionPath)
	if err != nil {
		return nil, fmt.Errorf("the scripture cannot be read: %w", err)
	}
	host, err := basaltcove.HostRegistry()
	if err != nil {
		return nil, fmt.Errorf("the host registry is invalid: %w", err)
	}
	realm, err = genesis.SummonRealm(scripture, host)
	if err != nil {
		return nil, fmt.Errorf("the aion refused to be summoned: %w", err)
	}
	return realm, nil
}

// report renders the witness in the register of the gate's other checkers.
func (w *witness) report(out *os.File, verbose bool) {
	standing := "the tier-7 probe"
	if w.tier4 {
		standing = "the tier-4 counterfactual"
	}
	if w.admitted {
		standing = "the admitted probe"
	}
	fmt.Fprintf(out, "basalt cove — %s stands\n", standing)
	if verbose {
		for _, deed := range w.carved {
			fmt.Fprintf(out, "  deed %-4d %-32s moment %d\n",
				deed.Event.LedgerPosition, deed.Event.Type, deed.Event.WorldTime)
		}
	}
	fmt.Fprintf(out, "  scripture   %s\n", w.scripture)
	fmt.Fprintf(out, "  aion        %s (%s)\n", w.aion, w.contentHash)
	fmt.Fprintf(out, "  run         %s\n", w.run)
	for _, moment := range w.moments {
		fmt.Fprintf(out, "  moment %-4d %-9s %-22s %s\n",
			moment.moment, moment.verb, moment.target, moment.verdict)
	}
	if w.admitted {
		fmt.Fprintf(out, "  entrance    %s, lease %s\n", w.entrance.verdict, w.entrance.lease)
		fmt.Fprintf(out, "  lease       %s\n", w.lease)
	}
	fmt.Fprintf(out, "  terminal    %s (%s) at moment %d\n", w.outcome, w.disposition, w.terminalMoment)
	fmt.Fprintf(out, "  ledger      %d deeds, %d entropy draws\n", w.deeds, w.entropy)
	if w.goldenNamed {
		fmt.Fprintf(out, "  history     %s  matches the golden run\n", w.history)
		fmt.Fprintf(out, "  state       %s  matches the golden run\n", w.state)
	} else {
		fmt.Fprintf(out, "  history     %s\n", w.history)
		fmt.Fprintf(out, "  state       %s\n", w.state)
		fmt.Fprintf(out, "  golden      no golden run is pinned for the admitted path\n")
	}
	fmt.Fprintf(out, "  replay      %d deeds re-executed, verified\n", w.replayDeeds)
	if w.viewEvents > 0 {
		fmt.Fprintf(out, "  view        %d events projected, payloads sealed\n", w.viewEvents)
	}
	if w.envelopeHash != "" {
		fmt.Fprintf(out, "  envelope    sealed: %s carried, hash %s\n", strings.Join(w.artifacts, ", "), w.envelopeHash)
	} else {
		fmt.Fprintf(out, "  envelope    refused — disposition %s declares no export\n", w.disposition)
	}
	for _, why := range w.whys {
		fmt.Fprintf(out, "  why         %s — roots: %s\n", why.fact, strings.Join(why.roots, " "))
	}
	fmt.Fprintln(out, "the world stands")
}
