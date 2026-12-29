// Command sanctify-aion is the gate's real checker for declared aions.
//
// It summons every aion it is given and reports, per aion, whether the host
// roster it is checking against would admit it. A refusal is written out in
// full — which aion, which declaration, which reference, and where the roster
// and the scripture part — because a refusal that cannot be read is a refusal
// nobody can act on. The command exits non-zero when any aion is refused, so
// the verification gate fails closed.
//
// The roster is the host's own claim about the implementations it installs, and
// it is offered from outside: the gate can therefore name a world admitted, or
// name it refused, without having been compiled around that world. What it can
// never do is read the roster off the scripture it is checking.
//
// This is not a linter. It runs the same strict loader the runtime runs, so a
// aion that passes here is a aion the runtime will admit under the same roster,
// and a aion that fails here would have failed at the threshold.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

const usageProse = `usage: sanctify-aion [-verbose] [-roster <document>]... <path>...

Each path is a aion scripture or a directory holding aion.json files.

A roster is the host's written claim about the implementations it installs and
the books it brought. Name none and the gate falls back to the roster this build
carries. Name one or more and they replace it, so that what the gate checks
against is what the operator wrote down. An entry whose seal is not yet known
may carry any placeholder: the refusal names the seal its contract produces.

Rosters are written in one of two forms. "origin-host-roster/1" installs
implementations. "origin-host-roster/2" also offers books, and either table may
stand alone, so a host may keep its implementations where it always kept them
and say separately which book it brought.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is the body of the command with its two streams named, so that the gate
// can be attacked in a test the same way an operator meets it.
func run(arguments []string, report, lament io.Writer) int {
	var rosters rosterPaths
	gate, verbose := gateFlags(lament, &rosters)
	if err := gate.Parse(arguments); err != nil {
		return 2
	}

	roots := gate.Args()
	if len(roots) == 0 {
		gate.Usage()
		return 2
	}

	aions, err := gather(roots)
	if err != nil {
		fmt.Fprintf(lament, "sanctify-aion: %v\n", err)
		return 2
	}
	if len(aions) == 0 {
		fmt.Fprintf(lament, "sanctify-aion: no aion scripture found in %s\n", strings.Join(roots, ", "))
		return 2
	}
	host, rosterName, err := hostRegistry(rosters)
	if err != nil {
		fmt.Fprintf(lament, "sanctify-aion: %v\n", err)
		return 2
	}

	refused := 0
	for _, aion := range aions {
		summoned, err := genesis.SummonRealmFile(aion, host)
		if err != nil {
			refused++
			// The lament is the product here: it names the aion and the reason,
			// so that a refusal is a fact on the record rather than a bare exit
			// code.
			fmt.Fprintf(lament, "refused %s\n    %v\n", aion, err)
			// The loader stops at the first thing wrong. Read the scripture
			// once more, now that it has already been refused, and say where
			// else it and the roster part.
			if scripture, readable := os.ReadFile(aion); readable == nil {
				for _, line := range hostDisagreements(scripture, host) {
					fmt.Fprintf(lament, "    %s\n", line)
				}
			}
			continue
		}

		fmt.Fprintf(report, "admitted %s\n", aion)
		realm := summoned.Realm()
		order := summoned.LawOrder()
		catalog := summoned.Catalog()
		fmt.Fprintf(report, "    aion    %s (%s)\n", realm.Identity.AionID, realm.Identity.Version)
		fmt.Fprintf(report, "    seal    %s\n", summoned.ContentHash())
		fmt.Fprintf(report, "    laws    %d in dependency order\n", len(order))
		fmt.Fprintf(report, "    fields  %d declared addresses\n", len(catalog.Fields()))

		// A package that named a book was admitted against a contract the host
		// wrote down, and the report says which one. Naming it is not a claim
		// about anything the gate has seen running.
		if book := realm.Identity.RulebookBinding; book != nil {
			fmt.Fprintf(report, "    book    %s (%s) matched by name, version and surface\n",
				realm.Identity.Rulebook, book.Version)
		}

		if idle := catalog.Unconsumed(); len(idle) > 0 {
			// Not a refusal: a declared address that no law or gaze reaches is
			// legal. It is reported because a runtime claiming to implement it
			// would be overstating itself.
			fmt.Fprintf(report, "    idle    %d address(es) no law or gaze reaches: %s\n",
				len(idle), strings.Join(idle, ", "))
		}
		if *verbose {
			describe(report, summoned, host)
		}
	}

	fmt.Fprintf(report, "\n%d aion(s) checked, %d admitted, %d refused\n",
		len(aions), len(aions)-refused, refused)
	// Admission is agreement between a scripture and a roster, and the report
	// must not be read as more than that. The implementations standing behind
	// those names are a separate possession of the host.
	fmt.Fprintf(report, "    roster  %s\n", rosterName)
	fmt.Fprint(report, "    proves  declared correspondence with that roster, and nothing else: an\n")
	fmt.Fprint(report, "            admitted aion cannot run until the host supplies the implementations\n")
	fmt.Fprint(report, "            standing behind these names.\n")

	if refused > 0 {
		return 1
	}
	return 0
}

// rosterPaths collects the -roster flag, which may be given more than once: a
// host that installs the implementations of two worlds may keep two documents,
// and joining them here is how one name installed twice is still a collision.
type rosterPaths []string

func (p *rosterPaths) String() string { return strings.Join(*p, ", ") }

func (p *rosterPaths) Set(value string) error {
	if strings.TrimSpace(value) == "" {
		return errors.New("a roster path cannot be empty")
	}
	*p = append(*p, value)
	return nil
}

func gateFlags(out io.Writer, rosters *rosterPaths) (*flag.FlagSet, *bool) {
	gate := flag.NewFlagSet("sanctify-aion", flag.ContinueOnError)
	gate.SetOutput(out)
	verbose := gate.Bool("verbose", false, "describe each admitted aion's bindings")
	gate.Var(rosters, "roster", "hold the aions to this host roster document; repeatable")
	gate.Usage = func() {
		fmt.Fprint(out, usageProse)
		gate.PrintDefaults()
	}
	return gate, verbose
}

// usageText renders everything this command offers, so that a test can hold the
// gate to the modes it is allowed to have.
func usageText() string {
	var rendered strings.Builder
	var rosters rosterPaths
	gate, _ := gateFlags(&rendered, &rosters)
	gate.Usage()
	return rendered.String()
}

// describe prints the resolved bindings behind an admitted aion.
func describe(report io.Writer, summoned *genesis.SummonedRealm, host genesis.HostRegistry) {
	fmt.Fprintln(report, "    implementations required:")
	for _, name := range summoned.Registry().Implementations() {
		fmt.Fprintf(report, "        %s\n", name)
	}

	// The book the package named, as the host wrote it down. A surface is a
	// list of words a host and a package agreed on; the seal proves those words
	// were not changed after registration. Neither is a statement about code.
	realm := summoned.Realm()
	if declared := realm.Identity.RulebookBinding; declared != nil {
		name := realm.Identity.Rulebook
		if offered, present := host.Book(name); present {
			fmt.Fprintln(report, "    book contract offered by the host:")
			fmt.Fprintf(report, "        %s %s over surface %s\n",
				offered.Name, offered.Version, strings.Join(offered.Surface, ", "))
			fmt.Fprintf(report, "        sealed %s\n", offered.Digest)
			fmt.Fprintln(report, "        a name, a version and a surface, and nothing more")
		}
	}

	fmt.Fprintln(report, "    verb authority:")
	verbLaw := summoned.VerbLaw()
	verbs := make([]spec.VerbID, 0, len(verbLaw))
	for verb := range verbLaw {
		verbs = append(verbs, verb)
	}
	sort.Slice(verbs, func(i, j int) bool { return verbs[i] < verbs[j] })
	for _, verb := range verbs {
		fmt.Fprintf(report, "        %s governed by %s\n", verb, verbLaw[verb])
	}

	fmt.Fprintln(report, "    field consumers:")
	catalog := summoned.Catalog()
	for _, field := range catalog.Fields() {
		consumers := catalog.Consumers(field.Path())
		if len(consumers) == 0 {
			continue
		}
		owners := make([]string, 0, len(consumers))
		for _, consumer := range consumers {
			owners = append(owners, consumer.Kind+":"+consumer.Owner)
		}
		sort.Strings(owners)
		fmt.Fprintf(report, "        %s <- %s\n", field.Path(), strings.Join(owners, ", "))
	}
}

// gather resolves each argument into the aion scriptures it names.
func gather(roots []string) ([]string, error) {
	aions := make([]string, 0, len(roots))
	var emptyDirs []string

	for _, root := range roots {
		info, err := os.Stat(root)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			aions = append(aions, filepath.Clean(root))
			continue
		}

		previousCount := len(aions)
		err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() || filepath.Base(path) != "aion.json" {
				return nil
			}
			aions = append(aions, filepath.Clean(path))
			return nil
		})
		if err != nil {
			return nil, err
		}
		if len(aions) == previousCount {
			emptyDirs = append(emptyDirs, root)
		}
	}

	if len(aions) == 0 {
		return nil, errors.New("no aion.json found")
	}
	if len(emptyDirs) > 0 {
		return nil, fmt.Errorf("no aion.json found in input directories: %q", emptyDirs)
	}
	sort.Strings(aions)
	return aions, nil
}
