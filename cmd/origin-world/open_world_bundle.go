package main

import (
	"context"
	"flag"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

const worldBundleOpenUsage = "open --bundle ABS [--json] [--no-browser [--exit-on-stdin-eof]]"
const worldBundleReceiptUsage = "Use open --bundle ABS with exactly one of --receipt-for WORLD/NAME:HEAD[/NAME:HEAD...] (or put :SCOPE on every history) or --expect-receipt sha256:<64 lowercase hex digits>. Do not use listening options."

func worldBundleRequested(args []string) bool {
	return slices.ContainsFunc(args, func(arg string) bool {
		return arg == "--bundle" || strings.HasPrefix(arg, "--bundle=") || worldBundleReceiptOption(arg)
	})
}

// Detect receipt selectors even when malformed arguments would let the flag
// parser consume one as a value or stop parsing before it.
func worldBundleReceiptOption(arg string) bool {
	name, _, _ := strings.Cut(arg, "=")
	switch name {
	case "--receipt-for", "--expect-receipt", "-receipt-for", "-expect-receipt":
		return true
	}
	return false
}

func openWorldBundleWithStdin(ctx context.Context, args []string, emit entry.Emit, stdin *os.File) (openErr error) {
	flags := flag.NewFlagSet("open --bundle", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var root string
	flags.Func("bundle", "", func(value string) error {
		if root != "" || value == "" {
			return entry.Invalid(worldBundleOpenUsage)
		}
		root = value
		return nil
	})
	var quiet, eof, jsonOutput bool
	bind := func(name string, destination *bool) {
		flags.BoolFunc(name, "", func(value string) error {
			if value != "true" || *destination {
				return entry.Invalid(worldBundleOpenUsage)
			}
			*destination = true
			return nil
		})
	}
	bind("no-browser", &quiet)
	bind("exit-on-stdin-eof", &eof)
	bind("json", &jsonOutput)
	receiptFor := flags.String("receipt-for", "", "")
	expectReceipt := flags.String("expect-receipt", "", "")
	receiptOptions := 0
	for _, arg := range args {
		if worldBundleReceiptOption(arg) {
			receiptOptions++
		}
	}
	parseErr := flags.Parse(args)
	enableWorldCLIJSON(ctx, jsonOutput)
	if receiptOptions != 0 {
		if parseErr != nil || root == "" || flags.NArg() != 0 ||
			receiptOptions != 1 || (*receiptFor == "") == (*expectReceipt == "") || quiet || eof {
			return entry.Invalid(worldBundleReceiptUsage)
		}
		row, err := entry.OpenWorldBundleReceipt(ctx, installedWorldEngine("", entry.Residences{}), root, *receiptFor, *expectReceipt)
		if err != nil {
			return err
		}
		return emit(row)
	}
	if parseErr != nil || root == "" || flags.NArg() != 0 {
		return entry.Invalid(worldBundleOpenUsage)
	}
	serveCtx, finish, err := openLifetime(ctx, quiet, eof, stdin)
	if err != nil {
		return err
	}
	defer func() { openErr = finish(openErr) }()
	// Like ordinary open, validate with the caller's context so an already
	// closed input pipe does not change the meaning of validation.
	book, err := entry.OpenWorldBundle(ctx, installedWorldEngine("", entry.Residences{}), root)
	if err != nil {
		return err
	}
	return entry.ServeWorldBundle(serveCtx, book, func(row entry.Row) error {
		address, _ := row["address"].(string)
		row["url"] = address
		return emit(row)
	})
}

// openLifetime is shared with ordinary open. Standard input is a lifetime
// signal, never a request channel or a source of bundle contents.
func openLifetime(ctx context.Context, quiet, eof bool, stdin *os.File) (context.Context, func(error) error, error) {
	if !eof {
		return ctx, func(err error) error { return err }, nil
	}
	if !quiet {
		return nil, nil, entry.Invalid("--exit-on-stdin-eof must be used with --no-browser.")
	}
	if stdin == nil {
		return nil, nil, entry.Invalid("--exit-on-stdin-eof requires the caller to provide a dedicated standard input pipe.")
	}
	stat, err := stdin.Stat()
	if err != nil || stat.Mode()&os.ModeNamedPipe == 0 {
		return nil, nil, entry.Invalid("--exit-on-stdin-eof requires a usable dedicated standard input pipe.")
	}
	serveCtx, cancel := context.WithCancelCause(ctx)
	readFailure := entry.Invalid("Could not read from the standard input pipe. The local endpoint was stopped.")
	go func() {
		if _, err := io.Copy(io.Discard, stdin); err != nil {
			cancel(readFailure)
			return
		}
		cancel(nil)
	}()
	finish := func(err error) error {
		defer cancel(nil)
		if err == nil && context.Cause(serveCtx) == readFailure {
			return readFailure
		}
		return err
	}
	return serveCtx, finish, nil
}
