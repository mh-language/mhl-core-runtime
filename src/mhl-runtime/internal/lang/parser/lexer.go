package parser

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/alecthomas/participle/v2/lexer"
)

// The MHL token rules, hand-written. Each matches at the start of the
// remaining input and they are tried in this order, the first that matches
// winning (not the longest). As regular expressions, in Go's syntax:
//
//	Comment     //[^\n]*
//	Whitespace  [ \t\r\n]+
//	MLString    """[\s\S]*?"""
//	String      "(\\.|[^"\\])*"
//	Duration    [0-9]+(?:ms|s|m|h|d)\b
//	BadNumber   [0-9]+(?:\.[0-9]+)?[a-zA-Z_][a-zA-Z0-9_]*
//	Number      [0-9]+(?:\.[0-9]+)?
//	Ident       [a-zA-Z_][a-zA-Z0-9_]*
//	Punct       \.\.\.|\.\.|->|==|!=|>=|<=|&&|\|\||\?\.|\?\?|\+=|[-+*/%<>=!^(){}\[\]:,.?]
//
// Those expressions were the lexer itself (participle's lexer.MustSimple)
// until it was measured: the regexp engine clears state proportional to the
// remaining input for every rule it tries, so lexing grew with the square of
// the file and was a fifth of a parse. lexer_oracle_test.go keeps them as
// the oracle this scanner must agree with, token for token.
//
// Rule ordering is significant. MLString precedes String (three quotes
// before one), and Duration precedes Number so that `45s` is a single
// duration token rather than a number followed by an identifier. BadNumber
// sits between the two so a digit run glued directly to letters that is NOT
// a valid duration (`10.0d`, `1e5`, `5days`) lexes as one token the grammar
// has no rule for — the parser then rejects it with a clear "malformed
// number" error (see rejectBadNumber in parser.go) instead of splitting it
// into a number and a bare identifier that fails much later as "undefined
// variable". Within Punct, `...` (the array-literal spread prefix, see
// ast.Expr.Spread) precedes `..` (the slice-range separator, see ast.Slice),
// and both precede the single-char class so a `..` in source lexes as one
// token rather than two `.` (member-access) tokens; likewise `?.` (optional
// member access, see ast.Trailer), `??` (the null-coalescing operator, see
// ast.Expr) and `+=` (compound append/add assignment, see ast.AssignStmt)
// precede it so `x += y` lexes as one operator rather than `+` then `=`. A
// bare `?` is a token only for an optional object-shape field (`base?:
// string`, see ast.ShapeField); it is valid nowhere else in the grammar.
//
// The String rule is reached only by a `"""` that never closes: mhlLexer
// scans every other double-quoted string itself, with "${...}" nesting (see
// string_lexer.go). It stays a rule so the token type it names exists in
// Symbols() for the grammar's `@String` references and for unquoteMHLString.

// The token types, numbered the way lexer.MustSimple numbered the rule table
// above (EOF is -1, then one less per rule, in order), so nothing that kept
// a TokenType sees it change.
const (
	tokComment lexer.TokenType = -(iota + 2)
	tokWhitespace
	tokMLString
	tokString
	tokDuration
	tokBadNumber
	tokNumber
	tokIdent
	tokPunct
)

// mhlSymbols is what mhlLexer's Symbols returns. Participle reads it, never
// writes it.
var mhlSymbols = map[string]lexer.TokenType{
	"EOF":        lexer.EOF,
	"Comment":    tokComment,
	"Whitespace": tokWhitespace,
	"MLString":   tokMLString,
	"String":     tokString,
	"Duration":   tokDuration,
	"BadNumber":  tokBadNumber,
	"Number":     tokNumber,
	"Ident":      tokIdent,
	"Punct":      tokPunct,
}

// scanRule returns the type and byte length of the token the first matching
// rule finds at the start of s, or ok false when none matches (or s is
// empty).
func scanRule(s string) (typ lexer.TokenType, n int, ok bool) {
	switch {
	case s == "":
		return 0, 0, false
	case strings.HasPrefix(s, "//"):
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			return tokComment, i, true
		}
		return tokComment, len(s), true
	}
	if n = scanWhitespace(s); n > 0 {
		return tokWhitespace, n, true
	}
	if n = scanMLString(s); n > 0 {
		return tokMLString, n, true
	}
	if n = scanStringRule(s); n > 0 {
		return tokString, n, true
	}
	if n = scanDuration(s); n > 0 {
		return tokDuration, n, true
	}
	if n = scanBadNumber(s); n > 0 {
		return tokBadNumber, n, true
	}
	if n = scanNumber(s); n > 0 {
		return tokNumber, n, true
	}
	if n = scanIdent(s); n > 0 {
		return tokIdent, n, true
	}
	if n = scanPunct(s); n > 0 {
		return tokPunct, n, true
	}
	return 0, 0, false
}

func scanWhitespace(s string) int {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
		i++
	}
	return i
}

// scanMLString: the shortest `"""…"""`, whatever lies between.
func scanMLString(s string) int {
	if !strings.HasPrefix(s, `"""`) {
		return 0
	}
	if j := strings.Index(s[3:], `"""`); j >= 0 {
		return 3 + j + 3
	}
	return 0
}

// scanStringRule is the String rule exactly: a backslash takes the next
// character with it unless that is a newline (`.` excludes it), and the
// first quote not so taken ends the string.
func scanStringRule(s string) int {
	if s[0] != '"' {
		return 0
	}
	for i := 1; i < len(s); {
		switch s[i] {
		case '"':
			return i + 1
		case '\\':
			if i+1 >= len(s) || s[i+1] == '\n' {
				return 0
			}
			_, size := utf8.DecodeRuneInString(s[i+1:])
			i += 1 + size
		default:
			_, size := utf8.DecodeRuneInString(s[i:])
			i += size
		}
	}
	return 0
}

// scanDuration: digits, a unit, then a word boundary (`\b` is ASCII in Go:
// anything but [0-9A-Za-z_], or the end, follows). Taking fewer digits never
// helps, since a digit is no unit.
func scanDuration(s string) int {
	n := scanDigits(s)
	if n == 0 {
		return 0
	}
	if strings.HasPrefix(s[n:], "ms") && wordBoundaryAt(s, n+2) {
		return n + 2
	}
	if n < len(s) && strings.IndexByte("smhd", s[n]) >= 0 && wordBoundaryAt(s, n+1) {
		return n + 1
	}
	return 0
}

// wordBoundaryAt reports `\b` at s[i] after a word character.
func wordBoundaryAt(s string, i int) bool {
	return i >= len(s) || !isWordByte(s[i])
}

func scanBadNumber(s string) int {
	i := scanNumber(s)
	if i == 0 || i >= len(s) || !isIdentStart(s[i]) {
		return 0
	}
	i++
	for i < len(s) && isWordByte(s[i]) {
		i++
	}
	return i
}

// scanNumber: digits, then a fraction only when a digit follows the dot.
func scanNumber(s string) int {
	n := scanDigits(s)
	if n > 0 && n+1 < len(s) && s[n] == '.' && isDigit(s[n+1]) {
		n++
		n += scanDigits(s[n:])
	}
	return n
}

func scanIdent(s string) int {
	if !isIdentStart(s[0]) {
		return 0
	}
	i := 1
	for i < len(s) && isWordByte(s[i]) {
		i++
	}
	return i
}

// punctMulti is Punct's multi-character alternatives, in its order.
var punctMulti = [...]string{"...", "..", "->", "==", "!=", ">=", "<=", "&&", "||", "?.", "??", "+="}

func scanPunct(s string) int {
	for _, p := range punctMulti {
		if strings.HasPrefix(s, p) {
			return len(p)
		}
	}
	if strings.IndexByte("-+*/%<>=!^(){}[]:,.?", s[0]) >= 0 {
		return 1
	}
	return 0
}

func scanDigits(s string) int {
	i := 0
	for i < len(s) && isDigit(s[i]) {
		i++
	}
	return i
}

func isDigit(c byte) bool      { return '0' <= c && c <= '9' }
func isIdentStart(c byte) bool { return c == '_' || ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') }
func isWordByte(c byte) bool   { return isIdentStart(c) || isDigit(c) }

// invalidInput is the error for a position no rule matches, worded as
// participle's own lexer words it: the rest of the input, at most 16
// characters of it.
func invalidInput(pos lexer.Position, rest string) error {
	sample := []rune(rest)
	if len(sample) > 16 {
		sample = append(sample[:16], []rune("...")...)
	}
	return &lexer.Error{Msg: fmt.Sprintf("lexer: invalid input text %q", string(sample)), Pos: pos}
}
