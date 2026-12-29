package entry

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/origin-realm/origin/cmd/origin-world/internal/localmap"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

type LocalMapCarry struct {
	Map, Root, History, Output string
	AtGenesis                  bool // Require the whole committed source to be at step zero.
}

type CarriedLocalMap struct {
	Path, Map, Root, World string
	Head                   int
	Digest, Guide          string
}

// CarryLocalMap snapshots one explicitly selected map and its committed
// history, without importing any of the surrounding library.
func CarryLocalMap(ctx context.Context, opts LocalMapCarry) (CarriedLocalMap, error) {
	if err := ctx.Err(); err != nil {
		return CarriedLocalMap{}, err
	}
	if !valid(opts.History) {
		return CarriedLocalMap{}, bad("Local-map carry requires exactly one explicitly selected local history name")
	}
	if err := cleanCarryLocations(&opts.Map, &opts.Root, &opts.Output); err != nil {
		return CarriedLocalMap{}, err
	}
	m, raw, err := localmap.LoadSnapshot(opts.Map)
	if err != nil {
		return CarriedLocalMap{}, fmt.Errorf("--local-map: %w", err)
	}
	program := ResidentWorld(m.Program).program()
	// The explicit zero-head mode uses the committed lineage reader with
	// no authorized parents. It still requires an actual, unbranched cut.
	selection := carrySelection{names: []string{opts.History}, lineage: opts.AtGenesis}
	books := filepath.Join(opts.Root, m.ID())
	sourceReader := program.newReader()
	original, err := selection.capture(sourceReader, books)
	if err != nil {
		if opts.AtGenesis {
			return CarriedLocalMap{}, bad("Cannot verify the committed native genesis ledger for the selected map (the original ledger lock is required); nothing was published")
		}
		return CarriedLocalMap{}, bad("Cannot verify the committed, nonempty native history for the selected map (the original ledger lock is required); nothing was published")
	}
	book := original[0].History()
	head := len(book.States) - 1
	if opts.AtGenesis && head != 0 {
		return CarriedLocalMap{}, bad("Local-map carry --at 0 requires the current original ledger head to be step 0; it does not cut an existing history; nothing was published")
	}
	if len(book.Events) != head {
		return CarriedLocalMap{}, bad("Local-map carry accepts only consecutive native direct resident responses; nothing was published")
	}
	for i, event := range book.Events {
		if err := ctx.Err(); err != nil {
			return CarriedLocalMap{}, err
		}
		if event.Kind != "step" || event.Step != i+1 {
			return CarriedLocalMap{}, bad("Local-map carry does not accept non-native direct-response events; nothing was published")
		}
		// Use the map law on the physical payload. The normal host replay
		// can unwrap model envelopes before calling the world law; carry
		// admits only the exact native answer object on disk.
		if _, err := program.world.Advance(event.Step, book.States[i], event.Payload); err != nil {
			return CarriedLocalMap{}, bad(fmt.Sprintf("Step %d of the local map contains an answer record that cannot be carried; nothing was published", event.Step))
		}
	}

	result := CarriedLocalMap{Map: "map.json", Root: "histories", World: m.ID(), Head: head, Digest: book.Digest}
	result.Guide = localMapCarryGuide(result, opts.History)
	sources := append([]string{opts.Root}, selection.sourcePaths(books)...)
	published, err := resident.PublishBundle(opts.Output, sources, func(stage string) error {
		if err := writeCarryFile(filepath.Join(stage, result.Map), raw); err != nil {
			return err
		}
		stageRoot, err := selection.writeHistories(stage, m.ID(), original)
		if err != nil {
			return err
		}
		if _, err := selection.verifyCopies(program.newReader(), filepath.Join(stageRoot, m.ID()), original); err != nil {
			return bad("The copy did not pass cold verification against the explicitly selected history's physical head and digest; nothing was published")
		}
		if err := writeCarryFile(filepath.Join(stage, "READ-ME.txt"), []byte(result.Guide)); err != nil {
			return err
		}
		if err := selection.recheckSource(sourceReader, books, original); err != nil {
			return bad("Cannot verify the same committed cut of the original history; nothing was published")
		}
		return ctx.Err()
	})
	if err != nil {
		if _, safe := err.(problem); safe || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return CarriedLocalMap{}, err
		}
		return CarriedLocalMap{}, bad("Cannot verify the source or completely publish to the new destination; nothing was published")
	}
	result.Path = published
	return result, nil
}

func localMapCarryGuide(bundle CarriedLocalMap, history string) string {
	locator := fmt.Sprintf("--local-map \"<absolute path to %s in the new directory>\" --root \"<absolute path to %s in the new directory>\" --history %s",
		bundle.Map, bundle.Root, history)
	return fmt.Sprintf(`Local plain-data map %s, history %s, original head %d, digest %s.
This carries only the original map and this complete original history, without redaction; provide it only to people already authorized to read the complete map and history.
Copy the entire bundle to your own new directory, preserving the directory hierarchy under histories and the empty owner.lock; do not select only nonempty files; do not write inside the published bundle.
Use the same-version program to explicitly select the new copy and verify it first after replacing the paths in angle brackets:
origin-world verify %s --json
Compare the world ID, history name, head, and digest with the known original values provided by the sender; only if they match, continue answering in your own copy:
origin-world decide %s --at %d
Do not use run, and do not use open --bundle. The copy does not establish a new identity, grant additional permission, or change the original history.
`, bundle.World, history, bundle.Head, bundle.Digest, locator, locator, bundle.Head)
}
