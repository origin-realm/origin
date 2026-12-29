package house

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/worldpack/oh"
)

type localGitContextKey struct{}

func localGit(ctx context.Context) context.Context {
	return context.WithValue(ctx, localGitContextKey{}, true)
}

func repositoryEnv() []string {
	var env []string
	for _, value := range os.Environ() {
		key, _, _ := strings.Cut(value, "=")
		if !strings.HasPrefix(strings.ToUpper(key), "GIT_") {
			env = append(env, value)
		}
	}
	return append(env, "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
}

func repositoryEnvFor(ctx context.Context) []string {
	env := repositoryEnv()
	if ctx.Value(localGitContextKey{}) != nil {
		// Even a missing object in a partial clone must not reach a promisor.
		env = append(env, "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=file")
	}
	return env
}

func answerPath(t task) string { return ".oh-answers/" + t.ID + ".json" }

func (h *host) answerRepo(ctx context.Context) (string, error) {
	name := filepath.Join(h.dir, "answers.git")
	if _, err := os.Stat(filepath.Join(name, "HEAD")); err == nil {
		return name, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	// Borrow source objects read-only. New objects and refs belong to
	// the volume, never to the source checkout or any branch in it.
	repo, err := filepath.Abs(h.repo)
	if err != nil {
		return "", err
	}
	staging, err := os.MkdirTemp(h.dir, ".answer-repo-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(staging)
	dest := filepath.Join(staging, "objects.git")
	if _, err := git(ctx, repo, "clone", "--shared", "--bare", "--no-tags", "--template=", "--", repo, dest); err != nil {
		return "", err
	}
	return name, os.Rename(dest, name)
}

func answerGit(ctx context.Context, dir, index string, input []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-replace-objects", "--literal-pathspecs", "--git-dir=" + dir, "-c", "core.fsync=committed"}, args...)...)
	cmd.Env = repositoryEnvFor(ctx)
	if index != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+index)
	}
	// Fixed identity and timestamp make this stable across recovery.
	cmd.Env = append(cmd.Env, "GIT_AUTHOR_NAME=Oh", "GIT_COMMITTER_NAME=Oh",
		"GIT_AUTHOR_EMAIL=oh@localhost", "GIT_COMMITTER_EMAIL=oh@localhost",
		"GIT_AUTHOR_DATE=2000-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2000-01-01T00:00:00Z")
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("Git command failed in the deliverable repository: %s", args[0])
	}
	return out, nil
}

func (h *host) makeSubmission(ctx context.Context, t task, wake event, answer work, ref bridge.Digest) (oh.Submission, error) {
	data, err := json.Marshal(answer)
	if err != nil {
		return oh.Submission{}, err
	}
	commit, tree, scope, err := h.commitAnswer(ctx, t, data)
	if err != nil {
		return oh.Submission{}, err
	}
	s := oh.Submission{Commit: commit, Tree: tree, Scope: scope,
		By: oh.Actor{Name: wake.Who, Family: wake.Family}, CheckInput: stripDigest(ref)}
	if _, err = h.submittedAnswer(ctx, t, s); err != nil {
		return oh.Submission{}, err
	}
	return s, h.keepCommit(ctx, commit)
}

// keepCommit leaves an answer commit reachable in the volume's repository.
func (h *host) keepCommit(ctx context.Context, commit string) error {
	_, err := answerGit(ctx, filepath.Join(h.dir, "answers.git"), "", nil, "update-ref", "refs/oh/answers/"+commit, commit)
	return err
}

// commitAnswer writes one answer file on top of the pinned commit.
func (h *host) commitAnswer(ctx context.Context, t task, data []byte) (commit, tree string, scope oh.Ref, err error) {
	dir, err := h.answerRepo(ctx)
	if err != nil {
		return "", "", "", err
	}
	scratch, err := os.MkdirTemp(h.dir, ".answer-index-")
	if err != nil {
		return "", "", "", err
	}
	defer os.RemoveAll(scratch)
	index := filepath.Join(scratch, "index")
	run := func(input []byte, args ...string) (string, error) {
		out, err := answerGit(ctx, dir, index, input, args...)
		return strings.TrimSpace(string(out)), err
	}
	if _, err = run(nil, "read-tree", h.config.Commit); err != nil {
		return "", "", "", err
	}
	blob, err := run(data, "hash-object", "-w", "--stdin", "--no-filters")
	if err != nil {
		return "", "", "", err
	}
	if _, err = run(nil, "update-index", "--add", "--cacheinfo", "100644,"+blob+","+answerPath(t)); err != nil {
		return "", "", "", err
	}
	if tree, err = run(nil, "write-tree"); err != nil {
		return "", "", "", err
	}
	message := "Oh answer " + t.ID
	if h.config.Present && h.config.PresentInstance != "" {
		// Bind the formal ticket to this volume without changing the answer
		// tree or its bytes. A faithful copy retains the same instance.
		message += "\n\nOh-Present-Instance: " + h.config.PresentInstance
	}
	if commit, err = run(nil, "commit-tree", tree, "-p", h.config.Commit, "-m", message); err != nil {
		return "", "", "", err
	}
	scope, err = submissionScope(ctx, dir, h.config.Commit, t)
	return commit, tree, scope, err
}

func (h *host) submittedAnswer(ctx context.Context, t task, s oh.Submission) (work, error) {
	if h.config.Present {
		ctx = localGit(ctx)
	}
	var answer work
	dir := filepath.Join(h.dir, "answers.git")
	run := func(args ...string) ([]byte, error) { return answerGit(ctx, dir, "", nil, args...) }
	parents, err := run("rev-list", "--parents", "-n", "1", s.Commit)
	if err != nil {
		return answer, err
	}
	if strings.TrimSpace(string(parents)) != s.Commit+" "+h.config.Commit {
		return answer, errors.New("the deliverable must be a direct child of the revision pinned to this volume")
	}
	tree, err := run("rev-parse", "--verify", s.Commit+"^{tree}")
	if err != nil {
		return answer, err
	}
	if strings.TrimSpace(string(tree)) != s.Tree {
		return answer, errors.New("the deliverable's tree does not match its commit")
	}
	scope, err := submissionScope(ctx, dir, h.config.Commit, t)
	if err != nil {
		return answer, err
	}
	if scope != s.Scope {
		return answer, errors.New("the deliverable's scope does not match the source pinned to this volume")
	}
	diff, err := run("diff-tree", "--no-commit-id", "--name-status", "--no-renames", "-r", "-z", h.config.Commit, s.Commit)
	if err != nil {
		return answer, err
	}
	if string(diff) != "A\x00"+answerPath(t)+"\x00" {
		return answer, errors.New("a research submission commit may add only one answer file")
	}
	blob, err := run("ls-tree", "-z", s.Commit, "--", answerPath(t))
	if err != nil {
		return answer, err
	}
	if !bytes.HasPrefix(blob, []byte("100644 blob ")) {
		return answer, errors.New("the answer file must be plain text")
	}
	raw, err := run("cat-file", "blob", s.Commit+":"+answerPath(t))
	if err != nil {
		return answer, err
	}
	if stripDigest(bridge.DigestBytes(raw)) != s.CheckInput {
		return answer, errors.New("the answer file does not match the committed deliverable digest")
	}
	err = decode(raw, &answer)
	return answer, err
}

func submissionScope(ctx context.Context, dir, commit string, t task) (oh.Ref, error) {
	raw, err := answerGit(ctx, dir, "", nil, append([]string{"ls-tree", "-r", "-z", "--full-tree", commit, "--"}, t.Question.Scope...)...)
	return oh.BytesDigest(raw), err
}
