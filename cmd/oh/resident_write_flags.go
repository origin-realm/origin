package main

import (
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"
)

// These names come from the same registrations that production parsing uses.
// A flag pasted from a different write action can otherwise be swallowed just
// as readily as one from the current action. Read-only and global flags are
// not added to this namespace.
var residentWriteFlagNames = func() map[string]bool {
	names := map[string]bool{"h": true, "help": true} // Implicit FlagSet help.
	for _, action := range []string{"question", "claim", "submit", "review", "return", "once", "continue"} {
		f := flag.NewFlagSet(action, flag.ContinueOnError)
		switch action {
		case "once":
			registerResidentOnceFlags(f, &residentOnceOptions{})
		case "continue":
			registerResidentContinuationFlags(f, new(string), new([]string))
		default:
			if err := registerResidentFlags(f, action, true, &residentOptions{}, new(int)); err != nil {
				panic(err) // An action listed here must have a production registration.
			}
		}
		f.VisitAll(func(option *flag.Flag) { names[option.Name] = true })
	}
	return names
}()

func validateResidentReturnFlags(f *flag.FlagSet, args []string, materialOnly bool) error {
	var shift, draft bool
	for _, arg := range args {
		name, _, _ := strings.Cut(arg, "=")
		shift = shift || name == "--handoff" || name == "-handoff"
		draft = draft || name == "--body" || name == "-body" ||
			strings.HasPrefix(name, "-share") || strings.HasPrefix(name, "--share")
	}
	if !shift && !draft {
		return nil
	}
	if shift && !materialOnly {
		return errors.New("--handoff requires an ordinary material task with explicit --material; the claim was not returned")
	}
	if shift && draft {
		return errors.New("--handoff cannot be combined with --share-draft or --body; the claim was not returned")
	}
	shortFlag, route := "-share-draft", "Share draft: "
	explicit := "Use --share-draft explicitly to leave a draft, or omit it entirely; the claim was not returned"
	if shift {
		shortFlag, route = "-handoff", "Handoff: "
		explicit = "Use --handoff explicitly to return the claim, or omit it entirely; the claim was not returned"
	}
	normalized := slices.Clone(args) // The actual flag parser still receives the original arguments.
	for i, arg := range args {
		name, value, inline := strings.Cut(arg, "=")
		if name != shortFlag && name != "-"+shortFlag {
			continue
		}
		if !inline {
			normalized[i] += "=true"
		} else if value != "true" {
			return errors.New(explicit)
		}
	}
	if err := validateResidentPickFlags(f, normalized); err != nil {
		return errors.New(route + "Specify each option explicitly. Missing values, repeated options, or unknown options will not return the claim. For values starting with a hyphen, use --option=value")
	}
	return nil
}

func validateResidentWriteValues(f *flag.FlagSet, args []string) error {
	_, err := scanResidentWriteValues(f, args)
	return err
}

// FlagSet consumes any next token for a non-boolean option. If it spells a
// registered write flag, require --key=value to make the literal intent clear.
// Return the first token not handled (e.g. an unknown option or "--") so the
// caller can identify that slot without treating a consumed value as a flag.
func scanResidentWriteValues(f *flag.FlagSet, args []string) (int, error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") {
			return i, nil
		}
		name, inline := residentWriteOption(arg)
		option := f.Lookup(name)
		if option == nil {
			return i, nil
		}
		boolean, isBool := option.Value.(interface{ IsBoolFlag() bool })
		if inline || isBool && boolean.IsBoolFlag() || i+1 == len(args) {
			continue
		}
		next := args[i+1]
		if strings.HasPrefix(next, "-") {
			candidate, _ := residentWriteOption(next)
			if residentWriteFlagNames[candidate] {
				return i, fmt.Errorf("--%s is missing a value; --%s cannot be used as its value. For a literal value, use --%s=value", name, candidate, name)
			}
		}
		i++
	}
	return len(args), nil
}

func residentWriteOption(arg string) (name string, inline bool) {
	arg = strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-")
	name, _, inline = strings.Cut(arg, "=")
	return name, inline
}
