package types

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestRefinedStringsResolve(t *testing.T) {
	for name, want := range map[string]Type{"path": Path, "url": URL, "datetime": Datetime, "date": Date} {
		got, ok := Parse(name)
		if !ok || got.Kind != StringKind || got.Format != want.Format {
			t.Errorf("Parse(%q) = %+v, %v", name, got, ok)
		}
		if got.String() != name {
			t.Errorf("Parse(%q).String() = %q", name, got.String())
		}
	}
}

// A refinement never separates two types: string, path and url are one
// shape, statically compatible in every direction.
func TestRefinedStringsAreStrings(t *testing.T) {
	all := []Type{String, Path, URL, Datetime, Date}
	for _, a := range all {
		for _, b := range all {
			if !a.Equal(b) {
				t.Errorf("%s.Equal(%s) = false", a, b)
			}
			if err := CheckType("x", a, b); err != nil {
				t.Errorf("CheckType(%s, %s): %v", a, b, err)
			}
		}
	}
	if err := CheckType("x", Path, Number); err == nil {
		t.Error("a number passed as a path")
	}
}

func TestRefinedStringsJSONSchema(t *testing.T) {
	cases := map[string]struct {
		t    Type
		want map[string]any
	}{
		"path":     {Path, map[string]any{"type": "string", "format": "path"}},
		"url":      {URL, map[string]any{"type": "string", "format": "uri"}},
		"datetime": {Datetime, map[string]any{"type": "string", "format": "date-time"}},
		"date":     {Date, map[string]any{"type": "string", "format": "date"}},
		"string":   {String, map[string]any{"type": "string"}},
		"path[]":   {ArrayOf(Path), map[string]any{"type": "array", "items": map[string]any{"type": "string", "format": "path"}}},
	}
	for name, c := range cases {
		if got := c.t.JSONSchema(); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: JSONSchema() = %v, want %v", name, got, c.want)
		}
	}
}

func TestCheckPathAcceptsAnyString(t *testing.T) {
	for _, v := range []string{"", "./out/report.md", "/does/not/exist", `C:\Users\x`, "https://example.com"} {
		if err := Check("p", Path, v); err != nil {
			t.Errorf("Check(path, %q): %v", v, err)
		}
	}
	if err := Check("p", Path, 3.0); err == nil {
		t.Error("a number passed as a path")
	}
}

func TestCheckURL(t *testing.T) {
	good := []string{"https://example.com", "http://localhost:8080/mcp", "ws://h/x?q=1", "file://host/share/x"}
	bad := []string{"", "example.com", "/relative/path", "https://", "mailto:someone@example.com", "://x"}
	for _, v := range good {
		if err := Check("u", URL, v); err != nil {
			t.Errorf("Check(url, %q): %v", v, err)
		}
	}
	for _, v := range bad {
		if err := Check("u", URL, v); err == nil {
			t.Errorf("Check(url, %q) passed", v)
		}
	}
	if err := Check("u", URL, nil); err != nil {
		t.Errorf("null url: %v", err)
	}
	// Nested: an array of urls and an object field are checked too.
	if err := Check("u", ArrayOf(URL), []any{"https://a.example", "nope"}); err == nil || !strings.Contains(err.Error(), "u[1]") {
		t.Errorf("url[]: %v", err)
	}
	if err := Check("u", ObjectOf(map[string]Type{"endpoint": URL}), map[string]any{"endpoint": "nope"}); err == nil {
		t.Error("object field url passed")
	}
}

// The error never repeats the value: a URL may carry credentials.
func TestCheckURLDoesNotEchoTheValue(t *testing.T) {
	err := Check("u", URL, "user:secret@host")
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("err = %v", err)
	}
}

func TestCoerceRefinedStrings(t *testing.T) {
	if v, err := Coerce("p", Path, "./x"); err != nil || v != "./x" {
		t.Errorf("Coerce(path) = %v, %v", v, err)
	}
	if v, err := Coerce("u", URL, "https://example.com"); err != nil || v != "https://example.com" {
		t.Errorf("Coerce(url) = %v, %v", v, err)
	}
	if _, err := Coerce("u", URL, "example.com"); err == nil {
		t.Error("Coerce(url, bare host) passed")
	}
}

func TestCheckDatetimeAndDate(t *testing.T) {
	cases := []struct {
		t    Type
		v    string
		want bool
	}{
		{Datetime, "2026-01-31T09:30:00Z", true},
		{Datetime, "2026-01-31T09:30:00.123456789Z", true},
		{Datetime, "2026-01-31T09:30:00-03:00", true},
		{Datetime, "2026-01-31T09:30:00", false}, // no offset
		{Datetime, "2026-01-31 09:30:00Z", false},
		{Datetime, "2026-01-31", false},
		{Datetime, "2026-02-30T00:00:00Z", false},
		{Datetime, "", false},
		{Date, "2026-01-31", true},
		{Date, "2024-02-29", true},
		{Date, "2026-02-29", false},
		{Date, "2026-1-31", false},
		{Date, "31/01/2026", false},
		{Date, "2026-01-31T09:30:00Z", false},
		{Date, "", false},
	}
	for _, c := range cases {
		err := Check("d", c.t, c.v)
		if (err == nil) != c.want {
			t.Errorf("Check(%s, %q) = %v, want ok=%v", c.t, c.v, err, c.want)
		}
		if _, cerr := Coerce("d", c.t, c.v); (cerr == nil) != c.want {
			t.Errorf("Coerce(%s, %q) = %v, want ok=%v", c.t, c.v, cerr, c.want)
		}
	}
	if err := Check("d", Datetime, nil); err != nil {
		t.Errorf("null datetime: %v", err)
	}
	if err := Check("d", ArrayOf(Date), []any{"2026-01-31", "soon"}); err == nil || !strings.Contains(err.Error(), "d[1]") {
		t.Errorf("date[]: %v", err)
	}
}

// `int` is a number with no fraction; `integer` spells it, `float` spells
// `number`.
func TestIntIsAWholeNumber(t *testing.T) {
	for name, want := range map[string]string{"int": "int", "integer": "int", "float": "number", "number": "number"} {
		got, ok := Parse(name)
		if !ok || got.Kind != NumberKind || got.String() != want {
			t.Errorf("Parse(%q) = %s, %v, want %s", name, got, ok, want)
		}
	}
	if !Int.Equal(Number) || CheckType("n", Int, Number) != nil || CheckType("n", Number, Int) != nil {
		t.Error("int and number are not one shape")
	}
	if err := CheckType("n", Int, String); err == nil {
		t.Error("a string passed as an int")
	}
	if got := Int.JSONSchema(); !reflect.DeepEqual(got, map[string]any{"type": "integer"}) {
		t.Errorf("Int.JSONSchema() = %v", got)
	}
	if got := Number.JSONSchema(); !reflect.DeepEqual(got, map[string]any{"type": "number"}) {
		t.Errorf("Number.JSONSchema() = %v", got)
	}
	for _, v := range []float64{0, 3, -2, 1e15, 2.0} {
		if err := Check("n", Int, v); err != nil {
			t.Errorf("Check(int, %v): %v", v, err)
		}
	}
	for _, v := range []float64{2.5, -0.1, math.Inf(1), math.NaN()} {
		if err := Check("n", Int, v); err == nil {
			t.Errorf("Check(int, %v) passed", v)
		}
		if err := Check("n", Number, v); err != nil {
			t.Errorf("Check(number, %v): %v", v, err)
		}
	}
	if err := Check("n", Int, "3"); err == nil {
		t.Error("a string passed as an int")
	}
	if err := Check("n", Int, nil); err != nil {
		t.Errorf("null int: %v", err)
	}
	if err := Check("n", ArrayOf(Int), []any{1.0, 1.5}); err == nil || !strings.Contains(err.Error(), "n[1]") {
		t.Errorf("int[]: %v", err)
	}
	if v, err := Coerce("n", Int, "42"); err != nil || v != 42.0 {
		t.Errorf("Coerce(int, 42) = %v, %v", v, err)
	}
	if _, err := Coerce("n", Int, "4.2"); err == nil {
		t.Error("Coerce(int, 4.2) passed")
	}
	if v, err := Coerce("n", Number, "4.2"); err != nil || v != 4.2 {
		t.Errorf("Coerce(number, 4.2) = %v, %v", v, err)
	}
}
