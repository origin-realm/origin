package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/cmd/origin-world/internal/engine"
	"github.com/origin-realm/origin/cmd/origin-world/internal/localenv"
	"github.com/origin-realm/origin/worldpack/timeline"
)

func takeMainCarryFromExecutable(ctx context.Context, root string, in *bufio.Reader, out io.Writer) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return takeMainCarry(ctx, root, filepath.Dir(exe), in, out)
}

// go run can execute from a scratch tree or the evictable Go build cache,
// including when these are configured outside the operating system's temp.
var goRunProgramDir = regexp.MustCompile(`(?:^|/)(?:go-build[0-9]+/b[0-9]{3,}/exe|[0-9a-f]{2}/[0-9a-f]{64}-d)$`)

func takeMainCarry(ctx context.Context, root, programDir string, in *bufio.Reader, out io.Writer) error {
	root = filepath.FromSlash(root)
	if localenv.InTemp(programDir) || goRunProgramDir.MatchString(filepath.ToSlash(programDir)) {
		return errors.New("Use the ORIGIN terminal program after extracting or installing it, or compile it into a persistent directory you can write to; the copy will not be left in a temporary directory or Go build cache (do not use go run to receive a bundle)")
	}
	workspace, err := localenv.ResolveWorkspace(programDir, "")
	if err != nil {
		return err
	}
	home := filepath.Join(workspace.Root, "resumed-worlds")
	const incomingLocation = "Open incoming originals only from outside the resumed-worlds directory."
	// The path selects a validation mode, not the copy's provenance.
	// Never look up a working copy by world or cut.
	inResumeArea := false
	if relative, err := filepath.Rel(home, root); err == nil && filepath.IsLocal(relative) {
		parts := strings.Split(relative, string(filepath.Separator))
		if len(parts) != 2 || !strings.HasPrefix(parts[0], "world-") || !strings.HasPrefix(parts[1], "origin-bundle-") {
			return errors.New("Select the actual copy folder identified by the receipt." + incomingLocation)
		}
		inResumeArea = true
	}
	if relative, err := filepath.Rel(root, home); err == nil && filepath.IsLocal(relative) {
		return errors.New("Do not create your working copy inside the incoming directory; place the incoming package outside your local work location.")
	}
	abi := taskABI + " / " + engine.ABI
	pin, err := entry.ReadMainCarryPin(root, abi, inResumeArea)
	if err != nil {
		if inResumeArea {
			return fmt.Errorf("%w %s", err, incomingLocation)
		}
		return err
	}
	rulePath := filepath.Join(root, "task.star")
	source, ruleInfo, err := openCarryRule(rulePath)
	if err != nil || !pin.MatchesRule(source) || !hasTaskMarker(source) {
		return errors.New("The received rule bytes do not match the full-bundle receipt; the rule was not run.")
	}
	slot := ""
	choice := "trust-and-copy"
	fmt.Fprintf(out, "World handoff · Incoming item declaration (ledger not yet verified): Step %d is the handoff point in the source bundle (rule not yet run).\n", pin.Head)
	fmt.Fprintf(out, "Selected folder: %s\nWorld: %s · main\nHandoff-point fingerprint: %s\nRule source SHA-256: %s\n",
		escapeTaskTerminal(root), pin.World, pin.Digest, pin.RuleHash)
	if !inResumeArea {
		var nonce [6]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return err
		}
		name := fmt.Sprintf("world-%s-%x", time.Now().Format("20060102-150405"), nonce)
		slot = filepath.Join(home, name)
		fmt.Fprintf(out, "A copy will be created in your own workspace: %s\nThe incoming package will not be changed or replace any previous copy.\n", escapeTaskTerminal(slot))
	} else {
		choice = "trust-and-resume"
		fmt.Fprintln(out, "This is the step count when received, not the current head after your continuation. If you choose to continue, it will be written in the selected directory above.")
		fmt.Fprintln(out, "The directory and marker do not prove where it came from; if you are unsure you created this copy earlier, press Enter to exit."+incomingLocation)
	}
	if err := confirmMainCarryRule(ctx, in, out, source, choice); errors.Is(err, errSitLeave) {
		if inResumeArea {
			fmt.Fprintln(out, "Seat entry cancelled; this invocation did not run the displayed rule or continue the copy. The existing copy was preserved.")
		} else {
			fmt.Fprintln(out, "Cancelled. The rule was not run; no copy was created or rewritten.")
		}
		return nil
	} else if err != nil {
		return err
	}

	// Confirmation is for this in-memory rule image only, not any package
	// text, adjacent file, future law, or next invocation.
	law, err := compileTask(source)
	if err != nil || law.id != pin.World {
		return errors.New("This rule cannot open the world specified by the full bundle.")
	}
	host := newTaskHost(law)
	copyDir := root
	receiptLabel := "You confirm this is your own copy"
	if !inResumeArea {
		receiptLabel = "your own copy"
		if err := timeline.CheckPortableDirectory(workspace.Root); err != nil {
			return err
		}
		if err := os.Mkdir(home, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		copyDir, err = entry.CarryLocalTask(ctx, entry.LocalTaskCarry{
			Root: filepath.Join(root, "histories"), Output: slot, History: "main",
			ABI: abi, RulePaths: []string{rulePath}, ExpectedMain: &pin,
			OpenRule: openCarryRule, CompileRule: compileCarryTask,
		})
		if err != nil {
			return err
		}
		copySource, info, err := openCarryRule(filepath.Join(copyDir, "task.star"))
		if err != nil || !bytes.Equal(copySource, source) {
			return errors.New("The newly copied rule has changed; the copy was not opened.")
		}
		ruleInfo = info
	}
	fmt.Fprintf(out, "%s: %s\n", receiptLabel, escapeTaskTerminal(copyDir))
	fmt.Fprintln(out, `Next time, in the local terminal, use the same program with sit --bundle "<absolute path to this copy>"; explicitly choosing trust-and-copy for an incoming package again will create another copy.`)
	fmt.Fprintln(out, "This is a working copy, not a handoff bundle re-exported after continuation.")
	target := sitTarget{root: filepath.Join(copyDir, "histories"), world: pin.World, history: "main"}
	if err := host.bind(entry.Engine{Root: target.root}).CheckMainCarryPrefix(pin); err != nil {
		return err
	}
	seat := &mainCarrySeat{workspaceRoot: workspace.Root, abi: abi, original: pin, ruleSource: string(source), ruleInfo: ruleInfo}
	return sitTaskWithHost(ctx, target, host, in, out, seat)
}

func confirmMainCarryRule(ctx context.Context, in *bufio.Reader, out io.Writer, source []byte, choice string) error {
	for {
		line, err := sitAnswer(ctx, in, out,
			"To view the rule source only, enter “show-rule”; the rule will not run. Only if you choose to run this rule locally and use the location above, enter “"+choice+"”. Press Enter to cancel.")
		if err != nil {
			return err
		}
		switch line {
		case choice:
			return nil
		case "show-rule":
			for _, line := range strings.Split(string(source), "\n") {
				if _, err := fmt.Fprintln(out, "| "+escapeTaskTerminal(strings.TrimSuffix(line, "\r"))); err != nil {
					return err
				}
			}
		default:
			fmt.Fprintln(out, "Agreement has not been given yet; the rule was not run.")
		}
	}
}
