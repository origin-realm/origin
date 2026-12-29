package counter

// The house uses two judges: check.go in process and checker.py as a subprocess.
// The constants below record the upstream judge commits. The English edition
// translates prose and resource-limit diagnostics without changing the checks.
// Each judge returns its whole reply line without the newline. A refusal comes
// with ErrRejected; a time or memory limit gives ErrUnfinished and no reply.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"
)

// The commits the two judges were merged from; a permit for a real run names
// them. Move them when a newer judge is merged.
const (
	GoJudgeCommit = "3e0cf48e11556782785e7b6865e16af69075632b"
	PyJudgeCommit = "0b42b00980b7ca8c4762719d1a41849e7dba5ac9"
)

// ErrUnfinished is a judge that did not finish: 5 seconds or 1 GiB, exit code 3
// from a judge process. It is neither acceptance nor refusal.
var ErrUnfinished = errors.New("check unfinished: exceeded 5 seconds or 1 GiB")

// LedgerJudge is the judge recomputation uses when recording and replaying. A
// library call has to keep its own time (format 4.8d).
func LedgerJudge(certificate []byte) ([]byte, error) {
	return within(PythonLimit, Check, certificate)
}

// SecondJudge is the independent check made before anything is submitted.
func SecondJudge(ctx context.Context, certificate []byte) ([]byte, error) {
	return script(ctx, checkerScript, certificate)
}

// within bounds an in-process judge by time. It cannot bound its memory.
func within(limit time.Duration, judge Judge, input []byte) ([]byte, error) {
	type reply struct {
		line []byte
		err  error
	}
	done := make(chan reply, 1)
	go func() {
		line, err := judge(input)
		done <- reply{line, err}
	}()
	select {
	case r := <-done:
		return r.line, r.err
	case <-time.After(limit):
		return nil, ErrUnfinished
	}
}

// script runs a Python judge. The judge keeps its own limits; the longer one
// here only catches a judge that does not.
func script(ctx context.Context, source string, certificate []byte) ([]byte, error) {
	out, err := python(ctx, 2*PythonLimit, source, certificate)
	if err != nil {
		return nil, err
	}
	line := bytes.TrimRight(out, "\r\n")
	var verdict struct {
		Accepted bool `json:"accepted"`
	}
	if json.Unmarshal(line, &verdict) != nil || !verdict.Accepted {
		return line, ErrRejected
	}
	return line, nil
}
