package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/origin-realm/origin/worldpack/oh"
)

type gitRepo struct{ root string }

type revision struct {
	commit string
	tree   string
}

func gitEnvironment() []string {
	var env []string
	for _, value := range os.Environ() {
		key, _, _ := strings.Cut(value, "=")
		if !strings.HasPrefix(strings.ToUpper(key), "GIT_") {
			env = append(env, value)
		}
	}
	return append(env, "GIT_NO_REPLACE_OBJECTS=1", "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull)
}

func (r gitRepo) run(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir, cmd.Env = r.root, gitEnvironment()
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, err
	}
	return out, nil
}

func (r gitRepo) resolve(ctx context.Context, rev string) (revision, error) {
	commit, err := r.run(ctx, "rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return revision{}, err
	}
	version := revision{commit: strings.TrimSpace(string(commit))}
	tree, err := r.run(ctx, "rev-parse", "--verify", version.commit+"^{tree}")
	if err != nil {
		return revision{}, err
	}
	version.tree = strings.TrimSpace(string(tree))
	return version, nil
}

func (r gitRepo) visibleIndex(ctx context.Context) error {
	index, err := r.run(ctx, "ls-files", "-v", "-z")
	if err != nil {
		return err
	}
	for _, path := range strings.Split(string(index), "\x00") {
		if path != "" && !strings.HasPrefix(path, "H ") {
			return errors.New("checkout has hidden index entries")
		}
	}
	return nil
}

type tracked struct {
	path string
	raw  string
}

func (r gitRepo) tracked(ctx context.Context, commit string) ([]tracked, error) {
	out, err := r.run(ctx, "ls-tree", "-r", "-z", "--full-tree", commit)
	if err != nil {
		return nil, err
	}
	var files []tracked
	for _, item := range strings.Split(string(out), "\x00") {
		if item == "" {
			continue
		}
		_, path, ok := strings.Cut(item, "\t")
		if !ok {
			return nil, fmt.Errorf("invalid Git tree listing")
		}
		files = append(files, tracked{path: path, raw: item})
	}
	return files, nil
}

func scopeDigest(files []tracked, scope []string) oh.Ref {
	var raw strings.Builder
	for _, file := range files {
		for _, prefix := range scope {
			if prefix == "." || file.path == prefix || strings.HasPrefix(file.path, prefix+"/") {
				raw.WriteString(file.raw)
				raw.WriteByte(0)
				break
			}
		}
	}
	return oh.BytesDigest([]byte(raw.String()))
}

func (cmd command) check(parent context.Context, commit string, q oh.Question, timeout time.Duration) (*oh.Receipt, bool, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	version, err := cmd.repo.resolve(ctx, commit)
	if err != nil {
		return nil, false, err
	}
	// It is outside the source checkout and has no alternate objects or
	// source worktree files. Cleanup also happens on an ordinary interruption.
	runDir, err := os.MkdirTemp("", ".oh-check-")
	if err != nil {
		return nil, false, err
	}
	defer os.RemoveAll(runDir)
	if err := checkOutsideSource(runDir, cmd.repo.root); err != nil {
		return nil, false, err
	}
	checkout := filepath.Join(runDir, "repo")
	hooks := filepath.Join(runDir, "no-hooks")
	if err := os.Mkdir(hooks, 0700); err != nil {
		return nil, false, err
	}
	if _, err := cmd.repo.run(ctx, "clone", "--no-checkout", "--no-local", "--template=",
		"-c", "core.autocrlf=false", "-c", "core.hooksPath="+hooks, "--", cmd.repo.root, checkout); err != nil {
		return nil, false, err
	}
	git := gitRepo{root: checkout}
	if _, err := git.resolve(ctx, version.commit); err != nil {
		if _, err := git.run(ctx, "fetch", "--no-tags", "origin", version.commit); err != nil {
			return nil, false, err
		}
	}
	if _, err := git.run(ctx, "checkout", "--detach", version.commit); err != nil {
		return nil, false, err
	}
	head, err := git.resolve(ctx, "HEAD")
	if err != nil {
		return nil, false, err
	}
	if head != version {
		return nil, false, fmt.Errorf("checkout does not match requested commit and tree")
	}
	child := exec.CommandContext(ctx, q.Check[0], q.Check[1:]...)
	child.Dir, child.Env = checkout, gitEnvironment()
	child.WaitDelay = 2 * time.Second
	out := &checkOutput{fingerprint: sha256.New(), needle: []byte(q.RedContains)}
	child.Stdout, child.Stderr = out, out
	runErr := child.Run()
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	checked, err := git.resolve(ctx, "HEAD")
	if err != nil {
		return nil, false, fmt.Errorf("read checkout after check: %w", err)
	}
	if checked != head {
		return nil, false, fmt.Errorf("checkout commit or tree changed during check")
	}
	// A check can stage changes without moving HEAD, even if it then
	// restores the working files. Check both boundaries independently.
	// Newly generated, untracked test output is not part of the checkout.
	if _, err := git.run(ctx, "diff", "--cached", "--quiet", "--no-ext-diff", "--ignore-submodules=untracked", head.commit, "--"); err != nil {
		return nil, false, fmt.Errorf("checkout index changed during check: %w", err)
	}
	if _, err := git.run(ctx, "diff", "--quiet", "--no-ext-diff", "--ignore-submodules=untracked", "--"); err != nil {
		return nil, false, fmt.Errorf("tracked files changed during check: %w", err)
	}
	if err := git.visibleIndex(ctx); err != nil {
		return nil, false, err
	}
	exitCode := 0
	if runErr != nil {
		var exit *exec.ExitError
		if !errors.As(runErr, &exit) || exit.ExitCode() < 0 {
			return nil, false, runErr
		}
		exitCode = exit.ExitCode()
	}
	digest := oh.Ref(hex.EncodeToString(out.fingerprint.Sum(nil)))
	receipt := oh.NewReceipt(head.commit, head.tree, q.Check, exitCode, digest)
	return &receipt, exitCode == q.FailureCode() && out.found, nil
}

// The configured system temp directory may itself sit under the source.
// Compare directory identities after resolving links, not path spelling.
func checkOutsideSource(temp, source string) error {
	sourceInfo, err := os.Stat(source)
	if err != nil {
		return err
	}
	dir, err := filepath.EvalSymlinks(temp)
	if err != nil {
		return err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return err
	}
	for {
		info, err := os.Stat(dir)
		if err != nil {
			return err
		}
		if os.SameFile(info, sourceInfo) {
			return fmt.Errorf("check directory must be outside the source checkout")
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}

// checkOutput hashes everything, but only retains enough bytes to see a
// baseline failure marker split across writes.
type checkOutput struct {
	fingerprint hash.Hash
	needle      []byte
	tail        []byte
	found       bool
}

func (o *checkOutput) Write(data []byte) (int, error) {
	n, err := o.fingerprint.Write(data)
	if !o.found && len(o.needle) != 0 {
		combined := append(o.tail, data...)
		o.found = bytes.Contains(combined, o.needle)
		keep := min(len(combined), len(o.needle)-1)
		o.tail = append(o.tail[:0], combined[len(combined)-keep:]...)
	}
	return n, err
}
