package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/cmd/origin-world/packs"
	"github.com/origin-realm/origin/cmd/origin-world/packs/winter"
	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const trustedRuleSourceLimit = 16 << 10

// The operator, not a world declaration or a ledger, selects this source.
// Neither untrusted package loading nor any server route calls this function.
func localWorldEngine(root, ruleFile string) (entry.Engine, error) {
	e, err := trustedWorldEngine(root, ruleFile, "", "", false)
	if err != nil || e.LocalWinterRuleID == "" {
		return e, err
	}

	// trustedWinterWorld appends the one operator-selected portable law.
	// Register that exact instance for decide, without granting the bare
	// World a seat or changing ordinary explicit-rule commands.
	selected := e.Worlds[len(e.Worlds)-1]()
	program := entry.ResidentWorld(func() (pack.World, timeline.ScopedLaw, pack.LocalDecisionSeat) {
		return selected, timeline.ScopedLaw{}, winter.GuideLocalSeat(selected)
	})
	local := entry.NewCompiledEngine(root, entry.Residences{}, append(packs.Compiled(), program))
	local.LocalWinterRuleID = e.LocalWinterRuleID
	return local, nil
}

func trustedWorldEngine(root, ruleFile, forkFile, winterTarget string, allowTask bool, nextFiles ...string) (entry.Engine, error) {
	e, _, err := trustedWorldEngineWithTaskHost(root, ruleFile, forkFile, winterTarget, allowTask, nextFiles...)
	return e, err
}

func trustedWorldEngineWithTaskHost(root, ruleFile, forkFile, winterTarget string, allowTask bool, nextFiles ...string) (entry.Engine, taskHost, error) {
	e := entry.Engine{Root: root, Worlds: packs.Installed}
	if len(nextFiles) != 0 && (!allowTask || ruleFile == "" || forkFile == "" || winterTarget != "") {
		return e, taskHost{}, entry.Invalid("--trusted-next needs a local task-v1 --trusted-rule and --trusted-fork")
	}
	if ruleFile == "" {
		return installedWorldEngine(root, entry.Residences{}), taskHost{}, nil
	}
	source, err := readTrustedSource(ruleFile)
	if err != nil {
		return e, taskHost{}, err
	}
	if hasTaskMarker(bytes.TrimPrefix(source, []byte{0xef, 0xbb, 0xbf})) && !hasTaskMarker(source) {
		return e, taskHost{}, entry.Invalid("task-v1 source cannot start with a BOM")
	}
	if hasTaskMarker(source) {
		if !allowTask {
			return e, taskHost{}, entry.Invalid("task-v1 is only available to local world commands, not decide")
		}
		// An explicit old world identity selects winter before any compilation.
		// A mismatched pin is an error, not a reason to try the other adapter.
		if winterTarget != "" && forkFile == "" {
			e, err := trustedWinterWorld(e, source, winterTarget)
			return e, taskHost{}, err
		}
		host, err := loadTaskHost(source, forkFile, nextFiles, readTrustedSource)
		if err != nil {
			return e, taskHost{}, err
		}
		return host.bind(e), host, nil
	}
	if forkFile != "" {
		return e, taskHost{}, entry.Invalid("--trusted-fork needs a task-v1 --trusted-rule")
	}
	e, err = trustedWinterWorld(e, source, "")
	return e, taskHost{}, err
}

// Load only the operator's paths. Each rule is compiled and identified from
// the same source snapshot that its host retains for this invocation.
func loadTaskHost(rootSource []byte, forkFile string, nextFiles []string, readSource func(string) ([]byte, error)) (taskHost, error) {
	root, err := compileTask(rootSource)
	if err != nil {
		return taskHost{}, fmt.Errorf("load --trusted-rule: %w", err)
	}
	host := newTaskHost(root)
	if forkFile == "" {
		return host, nil
	}
	for i, path := range append([]string{forkFile}, nextFiles...) {
		flag := "--trusted-next"
		if i == 0 {
			flag = "--trusted-fork"
		}
		source, err := readSource(path)
		if err != nil {
			return taskHost{}, fmt.Errorf("load %s: %w", flag, err)
		}
		law, err := compileTask(source)
		if err != nil {
			return taskHost{}, fmt.Errorf("load %s: %w", flag, err)
		}
		if !host.appendLaw(law) {
			return taskHost{}, entry.Invalid(fmt.Sprintf("%s repeats selected task-v1 rule %q", flag, law.id))
		}
	}
	return host, nil
}

func collectTrustedNext(files *[]string) func(string) error {
	return func(path string) error {
		if strings.TrimSpace(path) == "" {
			return entry.Invalid("--trusted-next needs an explicit .star file")
		}
		*files = append(*files, path)
		return nil
	}
}

func trustedTaskEngine(e entry.Engine, a, b taskLaw) entry.Engine {
	host := newTaskHost(a)
	if b.program != nil {
		host.appendLaw(b)
	}
	return host.bind(e)
}

func (h taskHost) bind(e entry.Engine) entry.Engine {
	w := h.world()
	advance := w.Advance
	w.Advance = func(step int, previous, input []byte) ([]byte, error) {
		action, _, err := entry.DecodeRecordedTaskInput(input)
		if err != nil {
			return nil, err
		}
		return advance(step, previous, action)
	}
	e.LocalTaskRuleID = w.ID
	e.Worlds = []func() pack.World{func() pack.World { return w }}
	return e
}

func trustedWinterWorld(e entry.Engine, source []byte, expectedID string) (entry.Engine, error) {
	world, err := winter.PortableForID(source, expectedID)
	if err != nil {
		return e, fmt.Errorf("load --trusted-rule: %w", err)
	}
	e.Worlds = append(append([]func() pack.World(nil), e.Worlds...), func() pack.World { return world })
	e.LocalWinterRuleID = world.ID
	return e, nil
}

func readTrustedSource(ruleFile string) ([]byte, error) {
	if filepath.Ext(ruleFile) != ".star" {
		return nil, entry.Invalid("--trusted-rule needs a .star file")
	}
	info, err := os.Lstat(ruleFile)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > trustedRuleSourceLimit {
		return nil, entry.Invalid("--trusted-rule needs a regular file of at most 16 KiB")
	}
	file, err := os.Open(ruleFile)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	source, err := io.ReadAll(io.LimitReader(file, trustedRuleSourceLimit+1))
	if err != nil {
		return nil, err
	}
	if len(source) > trustedRuleSourceLimit {
		return nil, entry.Invalid("--trusted-rule source exceeds 16 KiB")
	}
	return source, nil
}
