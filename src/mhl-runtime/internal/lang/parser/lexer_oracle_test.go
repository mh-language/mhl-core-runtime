package parser

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/alecthomas/participle/v2/lexer"
)

// regexOracle is the rule table lexer.go's scanner replaced, verbatim: the
// lexer as it was, kept to check the scanner against.
var regexOracle = lexer.MustSimple([]lexer.SimpleRule{
	{Name: "Comment", Pattern: `//[^\n]*`},
	{Name: "Whitespace", Pattern: `[ \t\r\n]+`},
	{Name: "MLString", Pattern: `"""[\s\S]*?"""`},
	{Name: "String", Pattern: `"(\\.|[^"\\])*"`},
	{Name: "Duration", Pattern: `[0-9]+(?:ms|s|m|h|d)\b`},
	{Name: "BadNumber", Pattern: `[0-9]+(?:\.[0-9]+)?[a-zA-Z_][a-zA-Z0-9_]*`},
	{Name: "Number", Pattern: `[0-9]+(?:\.[0-9]+)?`},
	{Name: "Ident", Pattern: `[a-zA-Z_][a-zA-Z0-9_]*`},
	{Name: "Punct", Pattern: `\.\.\.|\.\.|->|==|!=|>=|<=|&&|\|\||\?\.|\?\?|\+=|[-+*/%<>=!^(){}\[\]:,.?]`},
})

// oracleLexAll lexes src the way mhlLexer did before the scanner: a fresh
// regexOracle sub-lexer per token, except a bare string-open quote, which
// scanStringSpan takes. It returns the tokens up to the first error.
func oracleLexAll(src string) ([]lexer.Token, error) {
	var toks []lexer.Token
	data, pos := src, lexer.Position{Line: 1, Column: 1}
	for {
		if data == "" {
			return append(toks, lexer.EOFToken(pos)), nil
		}
		var tok lexer.Token
		if strings.HasPrefix(data, `"`) && !strings.HasPrefix(data, `"""`) {
			end, ok := scanStringSpan(data)
			if !ok {
				return toks, &lexer.Error{Msg: "unterminated string literal", Pos: pos}
			}
			tok = lexer.Token{Type: tokString, Value: data[:end]}
		} else {
			sub, err := regexOracle.LexString("", data)
			if err != nil {
				return toks, err
			}
			if tok, err = sub.Next(); err != nil {
				return toks, err
			}
		}
		tok.Pos = pos
		toks = append(toks, tok)
		data = data[len(tok.Value):]
		pos.Advance(tok.Value)
	}
}

func lexAll(src string) ([]lexer.Token, error) {
	l, err := mhlLexer.(lexer.StringDefinition).LexString("", src)
	if err != nil {
		return nil, err
	}
	var toks []lexer.Token
	for {
		tok, err := l.Next()
		if err != nil {
			return toks, err
		}
		toks = append(toks, tok)
		if tok.EOF() {
			return toks, nil
		}
	}
}

// checkAgainstOracle fails t when the scanner and the oracle disagree on
// src: on any token, or on whether and why lexing fails. The oracle reported
// every rule failure at 1:1 (its sub-lexer's own origin), so where it fails
// only the message is compared, and the scanner must instead name the
// position lexing stopped at.
func checkAgainstOracle(t *testing.T, name, src string) {
	t.Helper()
	want, wantErr := oracleLexAll(src)
	got, gotErr := lexAll(src)
	n := min(len(want), len(got))
	for i := 0; i < n; i++ {
		if want[i] != got[i] {
			t.Fatalf("%s: token %d: scanner %#v, oracle %#v", name, i, got[i], want[i])
		}
	}
	if len(want) != len(got) {
		t.Fatalf("%s: scanner made %d tokens, oracle %d", name, len(got), len(want))
	}
	if (wantErr == nil) != (gotErr == nil) {
		t.Fatalf("%s: scanner error %v, oracle error %v", name, gotErr, wantErr)
	}
	if wantErr == nil {
		return
	}
	w, g := wantErr.(*lexer.Error), gotErr.(*lexer.Error)
	if w.Msg != g.Msg {
		t.Fatalf("%s: scanner error %q, oracle error %q", name, g.Msg, w.Msg)
	}
	stop := lexer.Position{Line: 1, Column: 1}
	if len(got) > 0 {
		last := got[len(got)-1]
		stop = last.Pos
		stop.Advance(last.Value)
	}
	if g.Pos != stop {
		t.Fatalf("%s: scanner error at %v, lexing stopped at %v", name, g.Pos, stop)
	}
}

// lexerEdgeCases are inputs where a rule's exact extent matters.
var lexerEdgeCases = []string{
	"", " ", "\t\r\n", "//", "// c", "// c\nx", "/", "/ /", "//\n//",
	`""`, `"a"`, `"a\"b"`, `"a\\"`, `"\`, `"a`, `"\n"`, "\"a\\\nb\"", `"${x}"`, `"${f("a}b")}"`,
	`""""""`, `"""a"""`, `"""a""""`, `"""""""`, `"""`, `""""`, `"""a`, `"""a""`, "\"\"\"a\nb\"\"\"",
	`""" x`, `"""\x`, "\"\"\"\\\n",
	"0", "12", "1.5", "1.", "1..5", "1...", ".5", "1.5.6",
	"5s", "5ms", "5m", "5h", "5d", "5mx", "5msx", "5ms_", "5m5", "12m5", "5s.", "5s(", "5mé", "5sé", "5ms\n",
	"5days", "1e5", "10.0d", "1.5e", "1.5_", "1_", "1.x", "1.5.x", "0x10", "9__",
	"a", "_", "a1", "_a_1", "A", "é", "aé", "a.b", "a?.b", "a??b", "a+=1", "a->b",
	"...", "..", ".", "->", "-", "==", "=", "!=", "!", ">=", ">", "<=", "<", "&&", "&", "||", "|", "?.", "??", "?",
	"+=", "+", "*", "/", "%", "^", "(", ")", "{", "}", "[", "]", ":", ",", "#", "@", "$", "~", "`", "'", ";", "\\",
	"a # b", "x\n  # bad\n}", "\x00", "\xff", "a\xffb", "\u00a0", "日本",
	"agent A {\n  command: \"x\"\n  timeout: 30s\n}\n",
	"step S { x = [1, ...xs][0..2] ?? y?.z }",
}

func TestLexerSymbolsMatchRegexOracle(t *testing.T) {
	if want := regexOracle.Symbols(); !maps.Equal(mhlSymbols, want) {
		t.Fatalf("Symbols() = %v, oracle %v", mhlSymbols, want)
	}
}

func TestLexerMatchesRegexOracleOnEdgeCases(t *testing.T) {
	for _, src := range lexerEdgeCases {
		checkAgainstOracle(t, strings.ReplaceAll(src, "\n", `\n`), src)
	}
}

// mhSourceBlock is a ```mh fenced block of a skill.
var mhSourceBlock = regexp.MustCompile("(?s)```mh\n(.*?)```")

// TestLexerMatchesRegexOracleOnRepo checks the scanner against the oracle on
// every .mh/.mhl file of the repository and every ```mh block of its skills.
func TestLexerMatchesRegexOracleOnRepo(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "src", "mhl-runtime", "go.mod")); err != nil {
		t.Skip("not inside the mhl-lang repository")
	}
	checked := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "target", "dist":
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(path)
		isSkill := ext == ".md" && strings.Contains(filepath.ToSlash(path), "/skills/")
		if ext != ".mh" && ext != ".mhl" && !isSkill {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if !isSkill {
			checkAgainstOracle(t, rel, string(raw))
			checked++
			return nil
		}
		for i, m := range mhSourceBlock.FindAllStringSubmatch(string(raw), -1) {
			checkAgainstOracle(t, rel+"#"+string(rune('0'+i%10)), m[1])
			checked++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 100 {
		t.Fatalf("checked only %d sources: is the corpus still where this test looks?", checked)
	}
}

func FuzzLexerMatchesRegexOracle(f *testing.F) {
	for _, src := range lexerEdgeCases {
		f.Add(src)
	}
	f.Fuzz(func(t *testing.T, src string) {
		checkAgainstOracle(t, "fuzz", src)
	})
}
