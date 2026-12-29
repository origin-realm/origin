package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

const localMapReturnUsage = "Read-only local map return query: could-return --local-map <absolute-map.json> --root <absolute-ledger-directory> --history <name> --at <current-step> --digest <full-ledger-fingerprint> --move <exit-ID> [--take <item-ID-at-point>] --whole-map [--json]."
const localMapReturnHelp = localMapReturnUsage + "\nUse verify --json with the selected map and history to get the current head, full-ledger digest, and exit IDs in state.exits. For a walking-only query, select an exit whose open value is true. To pick up an item before moving, use --take to explicitly select one item in state.items that can be picked up while empty-handed; in that case, use the exit state after pickup. Add --whole-map only if you have local permission to read the entire map and ledger and consent to this read. Both queries use the same ledger head before departure as their basis; this does not advance the world or give directions."

func runLocalMapReturn(ctx context.Context, args []string, emit entry.Emit) error {
	if len(args) == 1 && args[0] == "--help" {
		return emit(entry.Row{"v": 1, "ok": true, "type": "help", "message": localMapReturnHelp})
	}
	opts := flag.NewFlagSet("could-return", flag.ContinueOnError)
	opts.SetOutput(io.Discard)
	var r entry.LocalMapReturnRequest
	opts.StringVar(&r.Map, "local-map", "", "Explicitly selected absolute path to local map JSON")
	opts.StringVar(&r.Root, "root", "", "Explicitly selected absolute path to local history store")
	opts.StringVar(&r.History, "history", "", "Explicitly selected history name")
	opts.IntVar(&r.At, "at", -1, "Observed current step number")
	opts.StringVar(&r.Digest, "digest", "", "Observed current full-ledger fingerprint")
	opts.StringVar(&r.Move, "move", "", "One exit to query")
	opts.StringVar(&r.Take, "take", "", "Item at the current position to hypothetically pick up before moving")
	opts.BoolVar(&r.WholeMap, "whole-map", false, "Permission to read the entire map and ledger, and consent to this read")
	bindWorldCLIJSON(ctx, opts, "One JSON object per line")
	seen, err := parseWorldCLIFlags(opts, args, false)
	if err != nil || seen["take"] && r.Take == "" {
		return entry.Invalid("Unable to determine: invalid arguments.\n" + localMapReturnHelp)
	}
	result, err := entry.ReadLocalMapReturn(ctx, r)
	if err != nil {
		return err
	}
	answer := func(yes bool) string {
		if yes {
			return "Yes"
		}
		return "No"
	}
	departure := "Take the selected exit first"
	if r.Take != "" {
		departure = "Pick up the selected item, then take the selected exit"
	}
	message := fmt.Sprintf("Based on the last verified ledger head at step %d, assume %s; only the %d remaining steps after that head are counted.\nThe resident returns to the original position: %s.\nThe resident returns to the original position with all items in their original positions and held state: %s.\nThis does not restore step numbers, time, or marks; no action was performed.",
		r.At, departure, result.Remaining, answer(result.Returns), answer(result.Restores))
	return emit(entry.Row{
		"v": 1, "ok": true, "type": "local-map-return", "verified": true,
		"at": r.At, "remaining": result.Remaining, "acted": false,
		"returns": result.Returns, "restores": result.Restores, "message": message,
	})
}
