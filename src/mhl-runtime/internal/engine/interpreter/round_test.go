package interpreter

import (
	"math"
	"strings"
	"testing"
)

func TestNumberRounding(t *testing.T) {
	cases := []struct {
		n      float64
		method string
		args   []any
		want   float64
	}{
		{2.7, "floor", nil, 2},
		{-2.1, "floor", nil, -3},
		{5, "floor", nil, 5},
		{2.1, "ceil", nil, 3},
		{-2.7, "ceil", nil, -2},
		{5, "ceil", nil, 5},
		{2.7, "trunc", nil, 2},
		{-2.7, "trunc", nil, -2},
		{5, "trunc", nil, 5},
		{2.4, "round", nil, 2},
		{2.5, "round", nil, 3},
		{-2.5, "round", nil, -3},
		{2.5, "round", []any{0.0}, 3},
		{3.14159, "round", []any{2.0}, 3.14},
		{1234.5678, "round", []any{1.0}, 1234.6},
		{0.1 + 0.2, "round", []any{2.0}, 0.3},
		{1e300, "round", []any{15.0}, 1e300}, // too large to scale: unchanged
	}
	for _, c := range cases {
		got, err := callValueMethod(c.n, c.method, c.args, 0)
		if err != nil || got != c.want {
			t.Errorf("%v.%s(%v) = %v, %v, want %v", c.n, c.method, c.args, got, err, c.want)
		}
	}
}

// A result of zero is the plain one: -0.4 rounds to 0, not to a float64's -0.
func TestNumberRoundingHasNoNegativeZero(t *testing.T) {
	for _, c := range []struct {
		n      float64
		method string
	}{{-0.4, "round"}, {-0.4, "ceil"}, {-0.4, "trunc"}, {math.Copysign(0, -1), "floor"}} {
		got, err := callValueMethod(c.n, c.method, nil, 0)
		if err != nil || math.Signbit(got.(float64)) {
			t.Errorf("%v.%s() = %v, %v", c.n, c.method, got, err)
		}
	}
}

func TestNumberRoundingErrors(t *testing.T) {
	cases := []struct {
		receiver any
		method   string
		args     []any
		want     string
	}{
		{"2.5", "round", nil, "round() is not defined for a string value"},
		{[]any{1.0}, "floor", nil, "floor() is not defined for a array value"},
		{2.5, "floor", []any{1.0}, "floor() takes no arguments"},
		{2.5, "ceil", []any{1.0}, "ceil() takes no arguments"},
		{2.5, "trunc", []any{1.0}, "trunc() takes no arguments"},
		{"2.5", "trunc", nil, "trunc() is not defined for a string value"},
		{2.5, "round", []any{1.0, 2.0}, "round() takes at most one argument"},
		{2.5, "round", []any{1.5}, "decimal places must be a whole number from 0 to 15"},
		{2.5, "round", []any{-1.0}, "decimal places must be a whole number from 0 to 15"},
		{2.5, "round", []any{16.0}, "decimal places must be a whole number from 0 to 15"},
		{2.5, "round", []any{"2"}, "decimal places must be a whole number from 0 to 15"},
	}
	for _, c := range cases {
		_, err := callValueMethod(c.receiver, c.method, c.args, 0)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v.%s(%v): %v, want %q", c.receiver, c.method, c.args, err, c.want)
		}
	}
}
