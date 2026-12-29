package counter

import (
	"math/big"
	"strings"
)

// An affine form is immutable once published; index zero is its constant.
type form []*big.Int

func zeroForm(arity int) form {
	expr := make(form, arity+1)
	for i := range expr {
		expr[i] = new(big.Int)
	}
	return expr
}

func parseForm(value any, arity int) form { return parseFormAt(value, arity, "") }

func parseFormAt(value any, arity int, field string) form {
	parts := strings.Split(asString(value), ",")
	if len(parts) != arity+1 {
		if field != "" && arity >= 0 && arity < 9 && len(parts) >= 1 && len(parts) <= residentBytes {
			panic(widthFeedback{Code: "format", Field: field, Expected: arity + 1, Actual: len(parts)})
		}
		format()
	}
	expr := make(form, len(parts))
	for i, part := range parts {
		if len(part) == 0 || len(part) > 256 || (len(part) > 1 && part[0] == '0') {
			format()
		}
		for _, digit := range part {
			if digit < '0' || digit > '9' {
				format()
			}
		}
		expr[i], _ = new(big.Int).SetString(part, 10)
	}
	return expr
}

func identity(arity int) []form {
	values := make([]form, arity)
	for i := range values {
		values[i] = zeroForm(arity)
		values[i][i+1] = one
	}
	return values
}

func plusOne(expr form) form {
	next := append(form(nil), expr...)
	next[0] = new(big.Int).Add(expr[0], one)
	return next
}

func apply(expr form, arguments []form, arity int) form {
	result := zeroForm(arity)
	result[0].Set(expr[0])
	var product big.Int
	for i, argument := range arguments {
		if expr[i+1].Sign() == 0 {
			continue
		}
		for j, coefficient := range argument {
			if coefficient.Sign() != 0 {
				product.Mul(expr[i+1], coefficient)
				result[j].Add(result[j], &product)
			}
		}
	}
	return result
}

func instantiate(values, arguments []form, arity int) []form {
	result := make([]form, len(values))
	for i, value := range values {
		result[i] = apply(value, arguments, arity)
	}
	return result
}

func arguments(values []any, arity int) []form {
	forms := make([]form, len(values))
	for i, value := range values {
		forms[i] = parseForm(value, arity)
	}
	return forms
}

func witness(arity, coefficient int) []string {
	values := make([]string, arity)
	for i := range values {
		values[i] = "0"
	}
	if coefficient > 0 {
		values[coefficient-1] = "1"
	}
	return values
}

func plain(arity int, coefficients ...int) [][]string {
	points := make([][]string, len(coefficients))
	for i, coefficient := range coefficients {
		points[i] = witness(arity, coefficient)
	}
	return points
}
