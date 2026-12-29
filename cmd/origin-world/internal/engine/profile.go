package engine

import (
	"fmt"
	"math/big"
	"strings"

	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
)

const internalPrefix = "__portable_op_"
const maxSyntaxDepth = 64

func prepare(file *syntax.File) error {
	if len(file.Stmts) == 1 {
		if def, ok := file.Stmts[0].(*syntax.DefStmt); ok && def.Name.Name == "advance" && len(def.Params) == 1 {
			if param, ok := def.Params[0].(*syntax.Ident); ok && param.Name == "frame" {
				return statements(def.Body, 0)
			}
		}
	}
	return fmt.Errorf("rule must contain only def advance(frame):")
}

// FileProgram resolves names against Starlark's universe. Reject all remaining
// universe bindings, even references which are not visibly called in source:
// `len = some_builtin; len(...)` must not expand the call allowlist.
func checkBindings(file *syntax.File) error {
	var err error
	syntax.Walk(file, func(node syntax.Node) bool {
		if id, ok := node.(*syntax.Ident); ok {
			if binding, ok := id.Binding.(*resolve.Binding); ok && binding.Scope == resolve.Universal {
				err = fmt.Errorf("%s: builtin %s is not allowed", id.NamePos, id.Name)
			}
		}
		return err == nil
	})
	return err
}

func statements(body []syntax.Stmt, depth int) error {
	if depth > maxSyntaxDepth {
		return fmt.Errorf("rule syntax nesting exceeds %d", maxSyntaxDepth)
	}
	for _, stmt := range body {
		switch stmt := stmt.(type) {
		case *syntax.AssignStmt:
			id, ok := stmt.LHS.(*syntax.Ident)
			if !ok || strings.HasPrefix(id.Name, internalPrefix) {
				return fmt.Errorf("%s: assignment requires an ordinary local name", stmt.OpPos)
			}
			if stmt.Op != syntax.EQ {
				op := stmt.Op - syntax.PLUS_EQ + syntax.PLUS
				if op != syntax.PLUS && op != syntax.MINUS && op != syntax.STAR && op != syntax.SLASHSLASH && op != syntax.PERCENT {
					return fmt.Errorf("%s: operator %s is not allowed", stmt.OpPos, stmt.Op)
				}
				// Starlark resolves the read and write identifiers separately.
				read := *id
				stmt.RHS = &syntax.BinaryExpr{Op: op, OpPos: stmt.OpPos, X: &read, Y: stmt.RHS}
				stmt.Op = syntax.EQ
			}
			if err := expressions(depth, &stmt.RHS); err != nil {
				return err
			}
		case *syntax.ForStmt:
			id, ok := stmt.Vars.(*syntax.Ident)
			if !ok || strings.HasPrefix(id.Name, internalPrefix) {
				return fmt.Errorf("%s: for requires an ordinary local name", stmt.For)
			}
			if err := expressions(depth, &stmt.X); err != nil {
				return err
			}
			if err := statements(stmt.Body, depth+1); err != nil {
				return err
			}
		case *syntax.IfStmt:
			if err := expressions(depth, &stmt.Cond); err != nil {
				return err
			}
			if err := statements(stmt.True, depth+1); err != nil {
				return err
			}
			if err := statements(stmt.False, depth+1); err != nil {
				return err
			}
		case *syntax.ReturnStmt:
			if err := expressions(depth, &stmt.Result); err != nil {
				return err
			}
		case *syntax.BranchStmt:
			// Starlark checks where break, continue, and pass are legal.
		default:
			return fmt.Errorf("%s: statement %T is not allowed", syntax.Start(stmt), stmt)
		}
	}
	return nil
}

// Starlark still parses, resolves, compiles and executes the source. Only
// operations that can do excessive work within a VM step lower to checked
// calls; those calls use Starlark's native scalar operations after validation.
func expressions(depth int, items ...*syntax.Expr) error {
	if depth > maxSyntaxDepth {
		return fmt.Errorf("rule syntax nesting exceeds %d", maxSyntaxDepth)
	}
	for _, item := range items {
		if err := expression(depth+1, item); err != nil {
			return err
		}
	}
	return nil
}

func expression(depth int, item *syntax.Expr) error {
	switch expr := (*item).(type) {
	case nil:
	case *syntax.Ident:
		if strings.HasPrefix(expr.Name, internalPrefix) || expr.Name == "advance" {
			return fmt.Errorf("%s: identifier %s is reserved", expr.NamePos, expr.Name)
		}
	case *syntax.Literal:
		switch value := expr.Value.(type) {
		case int64:
			return nil
		case string:
			if expr.Token == syntax.STRING && validText(value) {
				return nil
			}
		}
		return fmt.Errorf("%s: expected a signed 64-bit integer or short UTF-8 string literal", expr.TokenPos)
	case *syntax.ParenExpr:
		return expressions(depth, &expr.X)
	case *syntax.IndexExpr:
		return expressions(depth, &expr.X, &expr.Y)
	case *syntax.CondExpr:
		return expressions(depth, &expr.Cond, &expr.True, &expr.False)
	case *syntax.ListExpr:
		for i := range expr.List {
			if err := expressions(depth, &expr.List[i]); err != nil {
				return err
			}
		}
	case *syntax.DictExpr:
		for _, entry := range expr.List {
			pair := entry.(*syntax.DictEntry)
			if err := expressions(depth, &pair.Key, &pair.Value); err != nil {
				return err
			}
		}
	case *syntax.UnaryExpr:
		switch expr.Op {
		case syntax.NOT, syntax.PLUS:
			return expressions(depth, &expr.X)
		case syntax.MINUS:
			if lit, ok := expr.X.(*syntax.Literal); ok {
				if number, ok := lit.Value.(*big.Int); ok && number.BitLen() == 64 && number.Uint64() == 1<<63 {
					*item = &syntax.Literal{Token: syntax.INT, TokenPos: expr.OpPos, Raw: "-" + lit.Raw, Value: int64(-1 << 63)}
					return nil
				}
			}
			if err := expressions(depth, &expr.X); err != nil {
				return err
			}
			*item = checkedCall(expr.Op, expr.OpPos, expr.X)
		default:
			return fmt.Errorf("%s: operator %s is not allowed", expr.OpPos, expr.Op)
		}
	case *syntax.BinaryExpr:
		switch expr.Op {
		case syntax.AND, syntax.OR:
			return expressions(depth, &expr.X, &expr.Y)
		case syntax.PLUS, syntax.MINUS, syntax.STAR, syntax.SLASHSLASH, syntax.PERCENT,
			syntax.EQL, syntax.NEQ, syntax.LT, syntax.LE, syntax.GT, syntax.GE, syntax.IN, syntax.NOT_IN:
			if err := expressions(depth, &expr.X, &expr.Y); err != nil {
				return err
			}
			*item = checkedCall(expr.Op, expr.OpPos, expr.X, expr.Y)
		default:
			return fmt.Errorf("%s: operator %s is not allowed", expr.OpPos, expr.Op)
		}
	case *syntax.CallExpr:
		switch fn := expr.Fn.(type) {
		case *syntax.Ident:
			if fn.Name != "len" && fn.Name != "range" {
				return fmt.Errorf("%s: call to %s is not allowed", fn.NamePos, fn.Name)
			}
		case *syntax.DotExpr:
			if fn.Name.Name != "get" {
				return fmt.Errorf("%s: only the dict get method is allowed", fn.NamePos)
			}
			if err := expressions(depth, &fn.X); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%s: indirect calls are not allowed", expr.Lparen)
		}
		for i := range expr.Args {
			if err := expressions(depth, &expr.Args[i]); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("%s: expression %T is not allowed", syntax.Start(expr), expr)
	}
	return nil
}

func checkedCall(op syntax.Token, pos syntax.Position, args ...syntax.Expr) *syntax.CallExpr {
	return &syntax.CallExpr{
		Fn:     &syntax.Ident{Name: operatorName(op), NamePos: pos},
		Lparen: pos, Args: args, Rparen: pos,
	}
}
