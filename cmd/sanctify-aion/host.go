package main

import (
	_ "embed"
	"fmt"
	"os"
	"strings"

	"github.com/origin-realm/origin/genesis"
)

// carriedRoster is the implementation authority this build falls back to when
// the operator names no roster of their own. It was once a table of Go
// literals, which meant this gate could not so much as look at a world this
// repository had never compiled: the only worlds it could speak about were the
// worlds it had been built around.
//
// Moving the table into a document changes who may answer, not what is asked.
// The roster is still the host's claim and never the world's. Deriving one from
// whatever a aion asks for would turn the host gate into an echo, so no path
// through this command reads a roster off the scripture it is checking.
//
//go:embed host-roster.json
var carriedRoster []byte

const carriedRosterName = "the roster carried by this build"

// hostRegistry owns the implementation authority for one run, and names where
// it came from so the report can say whose claim it held the scripture to.
//
// Named rosters replace the carried one rather than joining it. A host that
// installs both says both: an authority nobody wrote down is not an authority
// anybody can be held to. Rosters named together are owned one document at a
// time, so a complaint about a seal or a repeated name arrives with the file
// that made it, and then joined, so one name installed twice across two
// documents still collides.
//
// Both tables join the same way. A host that keeps its implementations in the
// document it always kept them in may say separately which book it brought, and
// one book offered twice across two documents is still a collision.
func hostRegistry(paths []string) (genesis.HostRegistry, string, error) {
	if len(paths) == 0 {
		registry, err := rosterRegistry(carriedRosterName, carriedRoster)
		return registry, carriedRosterName, err
	}

	var bindings []genesis.HostBinding
	var books []genesis.HostBook
	for _, path := range paths {
		document, err := os.ReadFile(path)
		if err != nil {
			return genesis.HostRegistry{}, "", err
		}
		offered, err := rosterRegistry(path, document)
		if err != nil {
			return genesis.HostRegistry{}, "", err
		}
		bindings = append(bindings, offered.Bindings()...)
		books = append(books, offered.Books()...)
	}

	named := strings.Join(paths, ", ")
	registry, err := genesis.NewHostRegistry(bindings...)
	if err != nil {
		return genesis.HostRegistry{}, "", fmt.Errorf("rosters %s: %w", named, err)
	}
	if len(books) > 0 {
		registry, err = registry.OfferBooks(books...)
		if err != nil {
			return genesis.HostRegistry{}, "", fmt.Errorf("rosters %s: %w", named, err)
		}
	}
	return registry, named, nil
}
