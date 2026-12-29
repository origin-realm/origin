package engine

import (
	"fmt"
	"strconv"
	"unicode/utf8"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

func operatorName(op syntax.Token) string {
	return internalPrefix + strconv.Itoa(int(op))
}

var predeclared = func() starlark.StringDict {
	builtins := starlark.StringDict{
		"True": starlark.True, "False": starlark.False, "None": starlark.None,
		"len":   starlark.Universe["len"],
		"range": starlark.NewBuiltin("range", boundedRange),
	}
	for _, op := range []syntax.Token{
		syntax.PLUS, syntax.MINUS, syntax.STAR, syntax.SLASHSLASH, syntax.PERCENT,
		syntax.EQL, syntax.NEQ, syntax.LT, syntax.LE, syntax.GT, syntax.GE, syntax.IN, syntax.NOT_IN,
	} {
		builtins[operatorName(op)] = starlark.NewBuiltin(op.String(), checkedOperator(op))
	}
	return builtins
}()

var nativeRange = starlark.Universe["range"]

func boundedRange(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	// Keep native range's machine-int arithmetic portable to 32-bit platforms.
	const maxEndpoint = 1_000_000
	for _, arg := range args {
		var n int64
		if err := starlark.AsInt(arg, &n); err != nil || n < -maxEndpoint || n > maxEndpoint {
			return nil, fmt.Errorf("range arguments must be integers between %d and %d", -maxEndpoint, maxEndpoint)
		}
	}
	return starlark.Call(thread, nativeRange, args, kwargs)
}

func validText(text string) bool {
	return len(text) <= maxText && utf8.ValidString(text)
}

func isScalar(value starlark.Value) bool {
	switch value.(type) {
	case starlark.NoneType, starlark.Bool, starlark.Int, starlark.String:
		return true
	default:
		return false
	}
}

func checkedOperator(op syntax.Token) func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
	return func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		x := args[0]
		if len(args) == 1 {
			return checkedInteger(starlark.Unary(op, x))
		}
		y := args[1]
		switch op {
		case syntax.EQL, syntax.NEQ, syntax.LT, syntax.LE, syntax.GT, syntax.GE:
			if !isScalar(x) || !isScalar(y) {
				return nil, fmt.Errorf("%s comparison requires scalar operands", op)
			}
			yes, err := starlark.Compare(op, x, y)
			return starlark.Bool(yes), err
		case syntax.IN, syntax.NOT_IN:
			if !isScalar(x) {
				return nil, fmt.Errorf("%s requires a scalar left operand", op)
			}
			return starlark.Binary(op, x, y)
		case syntax.PLUS:
			if left, ok := x.(starlark.String); ok {
				if right, ok := y.(starlark.String); ok {
					if len(left)+len(right) > maxText {
						return nil, fmt.Errorf("text concatenation exceeds %d bytes", maxText)
					}
					return starlark.Binary(op, x, y)
				}
			}
		}
		if _, ok := x.(starlark.Int); !ok {
			return nil, fmt.Errorf("%s requires integer operands", op)
		}
		if _, ok := y.(starlark.Int); !ok {
			return nil, fmt.Errorf("%s requires integer operands", op)
		}
		return checkedInteger(starlark.Binary(op, x, y))
	}
}

func checkedInteger(result starlark.Value, err error) (starlark.Value, error) {
	if err != nil {
		return nil, err
	}
	if integer, ok := result.(starlark.Int); ok {
		if _, fits := integer.Int64(); fits {
			return integer, nil
		}
	}
	return nil, fmt.Errorf("arithmetic result exceeds signed 64-bit integer range")
}
