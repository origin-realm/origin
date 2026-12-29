// Package engine compiles and runs portable, capability-free Starlark rules.
package engine

import (
	"fmt"
	"unicode/utf8"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// ABI identifies the interpreter dependency and the portable rule profile.
const ABI string = "starlark-go@v0.0.0-20231101134539-556fd59b42f6/portable-json-v1"

const (
	maxSource = 16 << 10
	maxFrame  = 64 << 10
	maxOutput = 2048
	maxText   = 4096
	maxDepth  = 32
	maxSteps  = 20000
)

// Program is an immutable compiled rule. Apply does not share evaluation state.
type Program struct {
	code *starlark.Program
}

// Compile accepts a single def advance(frame): in the portable Starlark subset.
func Compile(src []byte) (*Program, error) {
	if len(src) > maxSource || !utf8.Valid(src) {
		return nil, fmt.Errorf("rule source must be UTF-8 and at most %d bytes", maxSource)
	}
	file, err := (&syntax.FileOptions{}).Parse("rule.star", src, 0)
	if err != nil {
		return nil, err
	}
	if err := prepare(file); err != nil {
		return nil, err
	}
	code, err := starlark.FileProgram(file, predeclared.Has)
	if err != nil {
		return nil, err
	}
	if err := checkBindings(file); err != nil {
		return nil, err
	}
	return &Program{code: code}, nil
}

// Apply evaluates advance on one UTF-8 JSON object and returns a JSON object.
func (p *Program) Apply(frame []byte) ([]byte, error) {
	if p == nil || p.code == nil {
		return nil, fmt.Errorf("no compiled rule")
	}
	input, err := readFrame(frame)
	if err != nil {
		return nil, fmt.Errorf("frame: %w", err)
	}
	thread := &starlark.Thread{
		Name:  "portable rule",
		Print: func(*starlark.Thread, string) {},
		Load: func(*starlark.Thread, string) (starlark.StringDict, error) {
			return nil, fmt.Errorf("load is disabled")
		},
	}
	thread.SetMaxExecutionSteps(maxSteps)
	globals, err := p.code.Init(thread, predeclared)
	if err != nil {
		return nil, err
	}
	result, err := starlark.Call(thread, globals["advance"], starlark.Tuple{input}, nil)
	if err != nil {
		return nil, err
	}
	if _, ok := result.(*starlark.Dict); !ok {
		return nil, fmt.Errorf("advance must return a dict, got %s", result.Type())
	}
	out := output{data: make([]byte, 0, maxOutput)}
	if err := out.value(result, 0); err != nil {
		return nil, fmt.Errorf("result: %w", err)
	}
	return out.data, nil
}
