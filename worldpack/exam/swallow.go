package exam

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Swallowed type-checks the Go package in dir and reports the first place where
// an error is thrown away: assigned to _, returned by a bare call, or tested
// against nil and then neither passed on nor acted upon. A run never shows
// these, so the source is read instead. env is for the go command (nil: this
// process's); skip names files that are compiled but not reported on.
func Swallowed(ctx context.Context, dir string, env []string, skip ...string) error {
	cmd := exec.CommandContext(ctx, "go", "list", "-export", "-deps", "-json=ImportPath,Dir,Export,GoFiles,DepOnly", ".")
	cmd.Dir, cmd.Env, cmd.WaitDelay = dir, env, time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	raw, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("read world source: %w %s", err, stderr.String())
	}
	exports := map[string]string{}
	var target struct {
		ImportPath, Dir, Export string
		GoFiles                 []string
		DepOnly                 bool
	}
	for d := json.NewDecoder(bytes.NewReader(raw)); d.More(); {
		item := target
		item.GoFiles, item.DepOnly = nil, false
		if err := d.Decode(&item); err != nil {
			return err
		}
		exports[item.ImportPath] = item.Export
		if !item.DepOnly {
			target = item
		}
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, name := range target.GoFiles {
		file, err := parser.ParseFile(fset, filepath.Join(target.Dir, name), nil, 0)
		if err != nil {
			return err
		}
		files = append(files, file)
	}
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Uses: map[*ast.Ident]types.Object{}}
	config := types.Config{Importer: importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		return os.Open(exports[path])
	})}
	if _, err := config.Check(target.ImportPath, fset, files, info); err != nil {
		return fmt.Errorf("read world source: %w", err)
	}
	var found error
	report := func(at ast.Node, what string) {
		if p := fset.Position(at.Pos()); found == nil {
			found = fmt.Errorf("%s:%d: %s", filepath.Base(p.Filename), p.Line, what)
		}
	}
	for i, file := range files {
		if slices.Contains(skip, target.GoFiles[i]) {
			continue
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AssignStmt:
				dropped(info, n.Lhs, n.Rhs, report)
			case *ast.ValueSpec:
				names := make([]ast.Expr, len(n.Names))
				for i, name := range n.Names {
					names[i] = name
				}
				dropped(info, names, n.Values, report)
			case *ast.ExprStmt:
				if call, ok := n.X.(*ast.CallExpr); ok && returnsError(info, call) && !harmless(info, call) {
					report(n, "the error returned by this call is ignored")
				}
			case *ast.IfStmt:
				if forgets(info, n) {
					report(n, "the error is checked but ignored; return it or handle it explicitly")
				}
			}
			return true
		})
	}
	return found
}

func isError(t types.Type) bool {
	return t != nil && types.Identical(t, types.Universe.Lookup("error").Type())
}

// results are the types an expression yields: several for a call that returns several.
func results(info *types.Info, e ast.Expr) []types.Type {
	t := info.Types[e].Type
	tuple, ok := t.(*types.Tuple)
	if !ok {
		return []types.Type{t}
	}
	var out []types.Type
	for v := range tuple.Len() {
		out = append(out, tuple.At(v).Type())
	}
	return out
}

func dropped(info *types.Info, left, right []ast.Expr, report func(ast.Node, string)) {
	var values []types.Type
	for _, e := range right {
		types := results(info, e)
		if call, ok := e.(*ast.CallExpr); ok && harmless(info, call) {
			clear(types) // their places still count
		}
		values = append(values, types...)
	}
	for i, l := range left {
		if name, ok := l.(*ast.Ident); ok && name.Name == "_" && i < len(values) && isError(values[i]) {
			report(l, "the error is discarded by assignment to _")
		}
	}
}

func returnsError(info *types.Info, call *ast.CallExpr) bool {
	return slices.ContainsFunc(results(info, call), isError)
}

// harmless: writing to the console, to memory or into a hash, whose errors
// nobody checks, and json.Marshal, whose failure leaves nothing to pass on as
// if it had worked.
func harmless(info *types.Info, call *ast.CallExpr) bool {
	s, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	if f, ok := info.Uses[s.Sel].(*types.Func); ok && f.Pkg() != nil && f.Pkg().Path() == "fmt" {
		return strings.HasPrefix(f.Name(), "Print") || strings.HasPrefix(f.Name(), "Fprint")
	}
	if f, ok := info.Uses[s.Sel].(*types.Func); ok && f.Pkg() != nil && f.Pkg().Path() == "encoding/json" {
		return strings.HasPrefix(f.Name(), "Marshal")
	}
	receiver := info.Types[s.X].Type
	if receiver != nil {
		if o, _, _ := types.LookupFieldOrMethod(receiver, true, nil, "BlockSize"); o != nil {
			return true // hash.Hash
		}
	}
	t := fmt.Sprint(receiver)
	return strings.HasSuffix(t, "strings.Builder") || strings.HasSuffix(t, "bytes.Buffer")
}

// forgets: `if err != nil` whose body returns a nil error, or goes on without
// having looked at err, returned or panicked.
func forgets(info *types.Info, n *ast.IfStmt) bool {
	test, ok := n.Cond.(*ast.BinaryExpr)
	if !ok || test.Op != token.NEQ || !isError(info.Types[test.X].Type) || !info.Types[test.Y].IsNil() {
		return false
	}
	name, ok := test.X.(*ast.Ident)
	if !ok {
		return false
	}
	looked, left, nilled := false, false, false
	ast.Inspect(n.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.Ident:
			looked = looked || info.Uses[n] != nil && info.Uses[n] == info.Uses[name]
		case *ast.ReturnStmt:
			left = true
			if k := len(n.Results); k > 0 && info.Types[n.Results[k-1]].IsNil() {
				nilled = true
			}
		case *ast.CallExpr:
			if f, ok := n.Fun.(*ast.Ident); ok && f.Name == "panic" {
				left = true
			}
		}
		return true
	})
	return nilled || !looked && !left
}
