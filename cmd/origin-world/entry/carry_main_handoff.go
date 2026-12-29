package entry

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// MainCarryPin describes the original cut printed by the existing full
// task-v1 carry. It is copy metadata, not provenance or permission.
type MainCarryPin struct {
	World, RuleHash, Digest string
	Head                    int
}

var fullTaskWorld = regexp.MustCompile("^task-[a-z2-7]{52}$")
var fullTaskRuleHash = regexp.MustCompile("^[0-9a-f]{64}$")

// ReadMainCarryPin recognizes the existing single-law full main with no
// recorded ticket/work book. References-only uses a different receipt; it
// must not silently acquire the full-carry continuation path.
func ReadMainCarryPin(root, abi string, workingCopy bool) (MainCarryPin, error) {
	refused := bad("This is not a supported full main without a work book. Excerpts, references-only carries, and full carries with a work book cannot be seated from here; the rule was not run.")
	wanted := map[string]bool{"READ-ME.txt": false, "task.star": false, "histories": true}
	if workingCopy {
		wanted[mainCarryWorkMarker] = false
	}
	if !exactBundleDirectory(root, wanted) {
		return MainCarryPin{}, refused
	}
	f, err := timeline.OpenPortableFile(root, "READ-ME.txt")
	if err != nil {
		return MainCarryPin{}, refused
	}
	defer f.Close()
	// Only the fixed receipt header is data. Never print, evaluate, or run
	// the remaining package text, including example commands in it.
	raw, err := io.ReadAll(io.LimitReader(f, 4096))
	if err != nil || timeline.RecheckPortableFile(f) != nil {
		return MainCarryPin{}, refused
	}
	pin, ok := parseMainCarryPin(string(raw), abi)
	if !ok || workingCopy && !verifyMainCarryWorkMarker(root, pin) {
		return MainCarryPin{}, refused
	}
	library := filepath.Join(root, "histories")
	world := filepath.Join(library, pin.World)
	main := filepath.Join(world, "main")
	if !exactBundleDirectory(library, map[string]bool{pin.World: true}) {
		return MainCarryPin{}, refused
	}
	err = withIdleMainCarryWorld(world, workingCopy, func() error {
		if !exactBundleDirectory(main, map[string]bool{"cut.json": false, "history.jsonl": false, "owner.lock": false}) {
			return refused
		}
		lock, err := os.Lstat(filepath.Join(main, "owner.lock"))
		if err != nil || !lock.Mode().IsRegular() || lock.Size() != 0 {
			return refused
		}
		return nil
	})
	if err != nil {
		if !workingCopy {
			return MainCarryPin{}, refused
		}
		return MainCarryPin{}, err
	}
	return pin, nil
}

// A normal decision leaves this control lock behind when its writer exits.
// Only a selected local working copy admits it. The shared lock covers the
// check, never the resident's prompts or the subsequent write.
func withIdleMainCarryWorld(world string, workingCopy bool, check func() error) error {
	plain := map[string]bool{"main": true}
	if exactBundleDirectory(world, plain) {
		if err := check(); err != nil {
			return err
		}
		if !exactBundleDirectory(world, plain) {
			return bad("The history directory changed during verification; reopen. Nothing was resumed.")
		}
		return nil
	}
	refused := bad("The history directory or local control directory contains unsupported content. Nothing was resumed.")
	if !workingCopy {
		return refused
	}
	controlMain := filepath.Dir(meta(filepath.Join(world, "main"), "lock"))
	control := filepath.Dir(controlMain)
	controlDirs := func() bool {
		return exactBundleDirectory(world, map[string]bool{"main": true, filepath.Base(control): true}) &&
			exactBundleDirectory(control, map[string]bool{"main": true})
	}
	if !controlDirs() {
		return refused
	}
	busy := bad("The local copy's control lock is temporarily unavailable. Try again after another operation releases this copy; nothing was resumed.")
	lock, err := timeline.OpenPortableFile(controlMain, "lock")
	if err != nil {
		// The Windows portable read handle itself can meet a writer's
		// sharing restriction before the Chronos read lock is attempted.
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(32)) {
			return busy
		}
		return refused
	}
	defer lock.Close()
	intact := func() bool {
		info, err := lock.Stat()
		return err == nil && info.Size() == 0 && timeline.RecheckPortableFile(lock) == nil &&
			controlDirs() && exactBundleDirectory(controlMain, map[string]bool{"lock": false})
	}
	err = chronos.WithJournalReadOwnership(lock.Name(), func() error {
		if !intact() {
			return refused
		}
		if err := check(); err != nil {
			return err
		}
		if !intact() {
			return refused
		}
		return nil
	})
	if errors.Is(err, chronos.ErrJournalOwned) {
		return busy
	}
	return err
}

const mainCarryWorkMarker = "working-copy.txt"
const mainCarryVersion = "origin-task-full-main/v2"
const mainCarryWorkVersion = "origin-task-working-copy/v2"

// The receiver writes this marker inside its own staged working copy only.
// Even a matching marker is not permission to run or to write the copy.
func (p MainCarryPin) workMarker() string {
	return fmt.Sprintf("%s\n%s\n%d\n%s\n%s\n", mainCarryWorkVersion, p.World, p.Head, p.Digest, p.RuleHash)
}

func verifyMainCarryWorkMarker(root string, pin MainCarryPin) bool {
	f, err := timeline.OpenPortableFile(root, mainCarryWorkMarker)
	if err != nil {
		return false
	}
	defer f.Close()
	expected := pin.workMarker()
	got, err := io.ReadAll(io.LimitReader(f, int64(len(expected))+1))
	return err == nil && string(got) == expected && timeline.RecheckPortableFile(f) == nil
}

func parseMainCarryPin(header, abi string) (MainCarryPin, bool) {
	lines := strings.SplitN(strings.ReplaceAll(header, "\r\n", "\n"), "\n", 10)
	if len(lines) != 10 || lines[0] != mainCarryVersion || lines[1] != "Rule ABI: "+abi ||
		lines[6] != "Recorded ticket steps: none" || lines[7] != "" || lines[8] != "No work book included." {
		return MainCarryPin{}, false
	}
	world, worldOK := strings.CutPrefix(lines[2], "World: ")
	rule, ruleOK := strings.CutPrefix(lines[3], "task.star source SHA-256: ")
	digest, digestOK := strings.CutPrefix(lines[4], "Verified main digest: ")
	step, stepOK := strings.CutPrefix(lines[5], "Main step: ")
	head, err := strconv.Atoi(step)
	if !worldOK || !fullTaskWorld.MatchString(world) || !ruleOK || !fullTaskRuleHash.MatchString(rule) ||
		!digestOK || !nativeRootPattern.MatchString(digest) || !stepOK || err != nil || head < 1 || strconv.Itoa(head) != step {
		return MainCarryPin{}, false
	}
	return MainCarryPin{World: world, RuleHash: rule, Digest: digest, Head: head}, true
}

func (p MainCarryPin) MatchesRule(source []byte) bool {
	return fmt.Sprintf("%x", sha256.Sum256(source)) == p.RuleHash
}

// CheckMainCarryPrefix verifies the living copy separately from its frozen
// handoff receipt. A later head is normal; a different inherited cut is not.
func (e Engine) CheckMainCarryPrefix(pin MainCarryPin) error {
	if e.LocalTaskRuleID != pin.World {
		return bad("The explicitly selected rule does not match the full bundle's world")
	}
	world, err := e.find(pin.World)
	if err != nil {
		return err
	}
	dir := filepath.Join(e.Root, pin.World)
	return withIdleMainCarryWorld(dir, true, func() error {
		selected := carrySelection{names: []string{"main"}}
		histories, err := selected.capture(e.session(world), dir)
		if err != nil {
			return err
		}
		if head, digest := histories[0].Head(); head == pin.Head && digest == pin.Digest {
			return nil
		}
		inherited, err := histories[0].PrefixDigest(pin.Head)
		if err != nil || inherited != pin.Digest {
			return bad("The local copy did not inherit the original verified cut; will not continue")
		}
		return nil
	})
}
