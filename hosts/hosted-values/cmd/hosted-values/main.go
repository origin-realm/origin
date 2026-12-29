package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	values "github.com/origin-realm/origin/hosts/hosted-values"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		var failure *spec.HostValueReaderError
		fmt.Fprintf(os.Stderr, "error: %v\nhost_reader_error=%t typed_reader_error=%t\n", err, errors.Is(err, spec.ErrHostValueReader), errors.As(err, &failure))
		os.Exit(1)
	}
}

func run(arguments []string) error {
	flags := flag.NewFlagSet("hosted-values", flag.ContinueOnError)
	action := flags.String("action", "check", "check, write-package, run, resume, or verify")
	journal := flags.String("journal", "", "persistent journal path")
	packagePath := flags.String("package", "", "package path; empty constructs the authored package")
	outputDirectory := flags.String("output-dir", "", "new snapshot directory for run, resume, or verify; omitted writes no snapshots")
	until := flags.Int("until", len(values.Rows()), "exclusive authored row limit")
	binding := flags.String("binding", "matching", "matching, missing, nil, book, kind, implementation, version, digest, altered, reject-later, panic-later, or wrong-reader")
	if err := flags.Parse(arguments); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments: %v", flags.Args())
	}
	if *until < 0 || *until > len(values.Rows()) {
		return errors.New("row range outside authored scenario")
	}
	switch *action {
	case "check":
	case "write-package":
		if *packagePath == "" {
			return errors.New("write-package requires -package")
		}
	case "run", "resume", "verify":
		if *journal == "" {
			return errors.New("journal path required")
		}
	default:
		return fmt.Errorf("unknown action %q", *action)
	}
	outputSpecified := false
	flags.Visit(func(option *flag.Flag) {
		if option.Name == "output-dir" {
			outputSpecified = true
		}
	})
	if outputSpecified && (*outputDirectory == "" || (*action != "run" && *action != "resume" && *action != "verify")) {
		return errors.New("-output-dir requires a nonempty new directory and run, resume, or verify")
	}
	realm := values.Realm()
	readers := values.Readers()
	host, err := values.Host()
	if err != nil {
		return err
	}
	switch *binding {
	case "matching":
	case "missing":
		readers = readers[:1]
	case "nil":
		readers[0].Read = nil
	case "book":
		readers[0].Book = "another-book"
	case "kind":
		readers[0].Contract.Kind = "another-kind"
	case "implementation":
		readers[0].Contract.Implementation = "another-implementation"
	case "version":
		readers[0].Contract.Version = "2.0.0"
	case "digest":
		readers[0].Contract.ContractDigest = spec.ZeroDigest
	case "altered":
		realm.Identity.RulebookBinding.Values.Readers[0].ContractDigest = spec.ZeroDigest
		readers[0].Contract = realm.Identity.RulebookBinding.Values.Readers[0]
		registry, e := genesis.NewHostRegistry(host.Bindings()...)
		if e != nil {
			return e
		}
		book, _ := host.Book(values.Book)
		book.Values = realm.Identity.RulebookBinding.Values
		book.Digest, e = genesis.SealHostBook(book)
		if e != nil {
			return e
		}
		host, e = registry.OfferBooks(book)
		if e != nil {
			return e
		}
	case "reject-later", "panic-later":
		original := readers[0].Read
		readers[0].Read = func(raw json.RawMessage) error {
			if bytes.Equal(raw, values.AtomJSON(5)) {
				if *binding == "panic-later" {
					panic("deterministic later-history reader failure")
				}
				return errors.New("later value refused by changed implementation")
			}
			return original(raw)
		}
	case "wrong-reader":
		readers[0].Read = func(json.RawMessage) error { return nil }
	default:
		return fmt.Errorf("unknown binding mode %q", *binding)
	}
	raw, err := values.Scripture(realm)
	if err != nil {
		return err
	}
	if *packagePath != "" && *action != "write-package" {
		raw, err = os.ReadFile(*packagePath)
		if err != nil {
			return err
		}
	}
	if *action == "write-package" {
		if _, err := genesis.SummonRealmWithValues(raw, host, readers...); err != nil {
			return err
		}
		file, err := os.OpenFile(*packagePath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		if _, err := file.Write(raw); err != nil {
			_ = file.Close()
			return err
		}
		return file.Close()
	}
	admitted, err := genesis.SummonRealmWithValues(raw, host, readers...)
	if err != nil {
		return err
	}
	if *action == "check" {
		fmt.Printf("content_hash=%s pid=%d\n", admitted.ContentHash(), os.Getpid())
		return nil
	}
	before, readErr := os.ReadFile(*journal)
	exists := readErr == nil
	if readErr != nil && !os.IsNotExist(readErr) {
		return readErr
	}
	if *action == "run" && exists {
		return errors.New("run refuses an existing journal; use resume")
	}
	if *action != "run" && !exists {
		return errors.New("resume/verify requires an existing journal")
	}
	if *action != "run" && (len(before) == 0 || before[len(before)-1] != '\n') {
		return errors.New("resume/verify requires a nonempty journal ending in a complete line")
	}
	if err := distinctInputs(*packagePath, *journal); err != nil {
		return err
	}
	outputs, err := reserveSnapshots(*outputDirectory, *packagePath, *journal)
	if err != nil {
		return err
	}
	defer outputs.close()
	stone, err := chronos.OpenPersistentAionLedger(*journal, admitted)
	if err != nil {
		return err
	}
	defer stone.Release()
	var runtime *kernel.Runtime
	if *action == "verify" {
		runtime, err = kernel.NewRuntime(admitted, values.Run, values.Keeper, values.Bindings())
		if err != nil {
			return err
		}
		proof, e := stone.Verify(runtime, admitted.GenesisCheckpoint())
		if e != nil {
			return e
		}
		if !proof.Verified() {
			return proof.Divergence
		}
	} else if *action == "resume" {
		runtime, err = kernel.ResumeRuntime(admitted, values.Run, values.Keeper, values.Bindings(), stone)
		if err != nil {
			if runtime != nil {
				return errors.New("failed resume returned a runtime")
			}
			fmt.Fprintf(os.Stderr, "resume_runtime_nil=true journal_unverified=%t\n", errors.Is(stone.RequireVerifiedHistory(), chronos.ErrUnverifiedHistory))
			return err
		}
	} else if *action == "run" {
		runtime, err = kernel.NewRuntimeOnStone(admitted, values.Run, values.Keeper, values.Bindings(), stone)
		if err != nil {
			return err
		}
		if _, err = runtime.Begin(); err != nil {
			return err
		}
	} else {
		return fmt.Errorf("unknown action %q", *action)
	}
	next, err := runtime.NextMoment()
	// A verified replay need not expose a live moment; its committed state is
	// still checked against the last authored row by its history below.
	if *action != "verify" {
		if err != nil {
			return err
		}
		if next > spec.WorldMoment(len(values.Rows())) || next > spec.WorldMoment(*until) {
			return errors.New("row range outside authored scenario")
		}
		if next > 0 {
			if err := values.CheckRow(runtime, values.Rows()[int(next)-1]); err != nil {
				return fmt.Errorf("before first resumed write: %w", err)
			}
		}
		for _, row := range values.Rows()[int(next):*until] {
			if _, err = runtime.ProcessMoment(row.Moment, []spec.Prayer{values.RowPrayer(row)}); err != nil {
				return err
			}
			if err = values.CheckRow(runtime, row); err != nil {
				return err
			}
		}
		fresh, e := kernel.NewRuntime(admitted, values.Run, values.Keeper, values.Bindings())
		if e != nil {
			return e
		}
		proof, e := runtime.Verify(fresh)
		if e != nil {
			return e
		}
		if !proof.Verified() {
			return proof.Divergence
		}
	}
	history, err := spec.CanonicalBytes(runtime.History())
	if err != nil {
		return err
	}
	state, stateHash, err := runtime.Checkpoint()
	if err != nil {
		return err
	}
	if err := stone.Release(); err != nil {
		return err
	}
	after, err := os.ReadFile(*journal)
	if err != nil {
		return err
	}
	if !bytes.HasPrefix(after, before) {
		return errors.New("resume changed the saved prefix")
	}
	if *action == "verify" && !bytes.Equal(before, after) {
		return errors.New("verification changed journal bytes")
	}
	if err := outputs.write(history, state); err != nil {
		return err
	}
	report := map[string]any{"pid": os.Getpid(), "action": *action, "deeds": len(runtime.History()), "content_hash": admitted.ContentHash(), "state_hash": stateHash, "history_hash": spec.DigestOf(history), "journal_hash": spec.DigestOf(after), "prefix_bytes": len(before), "binding": *binding}
	rendered, _ := json.Marshal(report)
	fmt.Println(string(rendered))
	return nil
}
