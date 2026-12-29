package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/pack"
)

type authorRequest struct {
	Operation string
	Step      int
	State     []byte
	Input     []byte
	Sources   map[string]json.RawMessage `json:",omitempty"`
}

type authorReply struct {
	Ready       bool
	State       []byte
	View        map[string]any
	Error       string
	ReadSources []string
}

type authorProcess struct {
	cmd    *exec.Cmd
	input  io.WriteCloser
	output io.ReadCloser
	encode *json.Encoder
	decode *json.Decoder
	stderr *authorLog
	mu     sync.Mutex
}

// Cap the diagnostic tail without blocking compilation or a rule's stderr.
type authorLog struct {
	mu   sync.Mutex
	tail []byte
}

func (b *authorLog) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	const limit = 8192
	if len(p) >= limit {
		b.tail = append(b.tail[:0], p[len(p)-limit:]...)
	} else {
		if n := len(b.tail) + len(p) - limit; n > 0 {
			b.tail = append(b.tail[:0], b.tail[n:]...)
		}
		b.tail = append(b.tail, p...)
	}
	return len(p), nil
}

func (b *authorLog) text() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.tail))
}

func authorEnv() []string {
	var env []string
	for _, key := range []string{"PATH", "SYSTEMROOT", "WINDIR", "TMP", "TEMP", "TMPDIR"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}

// authorBuildEnv is what every go command over an author's source runs with.
// They share -trimpath too, or the exam would compile what the build just did.
func authorBuildEnv(cache string) []string {
	return append(authorEnv(), "GOWORK=off", "GOENV=off", "GOFLAGS=-trimpath", "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off", "CGO_ENABLED=0", "GOTMPDIR="+filepath.Dir(cache), "GOCACHE="+cache, "GOMODCACHE="+filepath.Join(cache, "modules"))
}

func buildAuthor(ctx context.Context, work, cache string) (string, error) {
	output := filepath.Join(work, "world-rules")
	if runtime.GOOS == "windows" {
		output += ".exe"
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-mod=readonly", "-o", output, ".")
	cmd.Dir = work
	cmd.Env = authorBuildEnv(cache)
	var diagnostic authorLog
	cmd.Stdout, cmd.Stderr = &diagnostic, &diagnostic
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("Go compilation did not complete: %w", ctx.Err())
		}
		if message := diagnostic.text(); message != "" {
			return "", errors.New(message)
		}
		return "", fmt.Errorf("Could not run the Go compiler: %w", err)
	}
	return output, nil
}

func startAuthorProcess(ctx context.Context, executable, dir string) (*authorProcess, error) {
	cmd := exec.Command(executable)
	cmd.Dir, cmd.Env = dir, authorEnv()
	stderr := new(authorLog)
	cmd.Stderr = stderr
	cmd.WaitDelay = time.Second
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		input.Close()
		output.Close()
		return nil, err
	}
	decode := json.NewDecoder(output)
	p := &authorProcess{cmd: cmd, input: input, output: output, encode: json.NewEncoder(input), decode: decode, stderr: stderr}
	reply, err := p.exchange(ctx, nil)
	if err != nil || !reply.Ready {
		p.close()
		if err == nil {
			err = errors.New("The world Go process did not check in; do not print from init or perform external operations")
		}
		return nil, err
	}
	return p, nil
}

func (p *authorProcess) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.kill()
}

func (p *authorProcess) kill() {
	if p.cmd != nil {
		_ = p.cmd.Process.Kill()
		_ = p.input.Close()
		_ = p.output.Close()
		_ = p.cmd.Wait()
		p.cmd = nil
	}
}

func (p *authorProcess) exchange(ctx context.Context, request *authorRequest) (authorReply, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd == nil {
		return authorReply{}, errors.New("The world Go process has exited; fix the issue and save")
	}
	type result struct {
		reply authorReply
		err   error
	}
	done := make(chan result, 1)
	go func() {
		if request != nil {
			if err := p.encode.Encode(request); err != nil {
				done <- result{err: err}
				return
			}
		}
		var r result
		r.err = p.decode.Decode(&r.reply)
		done <- r
	}()
	timer := time.NewTimer(authorPatience.answer)
	defer timer.Stop()
	select {
	case r := <-done:
		if r.err != nil {
			p.kill()
			if diagnostic := p.stderr.text(); diagnostic != "" {
				return authorReply{}, errors.New(diagnostic)
			}
			return authorReply{}, fmt.Errorf("Could not read a reply from the world Go process: %w", r.err)
		}
		if r.reply.Error != "" {
			return authorReply{}, errors.New(r.reply.Error)
		}
		return r.reply, nil
	case <-ctx.Done():
		p.kill()
		<-done
		return authorReply{}, ctx.Err()
	case <-timer.C:
		p.kill()
		<-done
		return authorReply{}, errors.New("The world Go function did not reply within 10 seconds; fix the issue and save")
	}
}

func (p *authorProcess) rules(ctx context.Context, inputs pack.SourceInputs, declaration *pack.Declaration) pack.SourceRules {
	sources := make(map[string]json.RawMessage)
	for _, s := range declaration.Sources {
		if raw, ok := inputs.TransportBytes(s.Key); ok {
			sources[s.Key] = raw
		}
	}
	call := func(request authorRequest) (authorReply, error) {
		request.Sources = sources
		reply, err := p.exchange(ctx, &request)
		for _, key := range reply.ReadSources {
			inputs.RecordRead(key)
		}
		return reply, err
	}
	state := func(op string, step int, previous, input []byte) ([]byte, error) {
		r, err := call(authorRequest{Operation: op, Step: step, State: previous, Input: input})
		if err == nil && (!utf8.Valid(r.State) || !json.Valid(r.State)) {
			return nil, fmt.Errorf("%s returned a state that is not UTF-8 JSON", op)
		}
		return r.State, err
	}
	view := func(raw []byte) (map[string]any, error) {
		r, err := call(authorRequest{Operation: "view", State: raw})
		return r.View, err
	}
	rules := pack.SourceRules{
		Initial: func() ([]byte, error) { return state("initial", 0, nil, nil) },
		Advance: func(step int, previous, input []byte) ([]byte, error) { return state("advance", step, previous, input) },
		Change:  func(step int, previous, input []byte) ([]byte, error) { return state("change", step, previous, input) },
		View:    view,
	}
	if space := declaration.Space; space != nil && space.Kind == "net" {
		rules.Cells = func(raw []byte) (map[string][]any, error) {
			answer, err := view(raw)
			if err != nil {
				return nil, err
			}
			data, ok := answer["cells"].(map[string]any)
			if !ok {
				return nil, errors.New(`For a network world, view must return a "cells" object, with each quantity array ordered by the nodes at that point in time`)
			}
			cells := make(map[string][]any, len(data))
			for key, rawValues := range data {
				values, ok := rawValues.([]any)
				if !ok {
					return nil, fmt.Errorf("Network world view: node values for quantity %q must be an array", key)
				}
				cells[key] = values
			}
			return cells, nil
		}
	}
	return rules
}

func checkAuthorWorld(w pack.World) error {
	initial, err := w.Initial()
	if err != nil {
		return err
	}
	again, err := w.Initial()
	if err != nil {
		return err
	}
	if !bytes.Equal(initial, again) {
		return errors.New("initial returned different states twice; world rules must be replayable")
	}
	// Probe without creating a native history. The full replay of old histories
	// is separate and still required, even when these calls succeed.
	changed, err := w.Change(0, initial, []byte("{}"))
	if err != nil {
		return err
	}
	states := [][]byte{initial, changed}
	if w.Steps > 0 {
		next, err := w.Advance(1, initial, []byte("{}"))
		if err != nil {
			return err
		}
		states = append(states, next)
	}
	for _, s := range states {
		answer, err := w.View(s)
		if err != nil {
			return err
		}
		if answer == nil {
			return errors.New("view must return an object containing quantities, not nil")
		}
		if w.Cells != nil {
			space, _, err := w.Declaration.Space.At(answer["space"])
			if err != nil {
				return err
			}
			cells, err := w.Cells(s)
			if err != nil {
				return err
			}
			for key, values := range cells {
				if len(values) != len(space.Nodes) {
					return fmt.Errorf("Network world view: quantity %q must have %d node values", key, len(space.Nodes))
				}
			}
		}
	}
	return nil
}
