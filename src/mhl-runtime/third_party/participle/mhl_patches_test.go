package participle

// Tests of the two changes mhl made to participle (see README.md): what each
// changes must not show.

import (
	"reflect"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/alecthomas/participle/v2/lexer"
)

// TestMHLStructLexerPeeksAcrossFieldsRepeatably: peeking past the end of a
// field, again and again, gives what the next Next does, and the tokens come
// out as lexing each tag afresh gives them, numbered by field.
func TestMHLStructLexerPeeksAcrossFieldsRepeatably(t *testing.T) {
	type grammar struct {
		A string `parser:"@Ident"`
		B string `parser:"'x' @Ident ( ',' @Ident )*"`
		C string `parser:"'y'?"`
	}
	typ := reflect.TypeOf(grammar{})

	var want []lexer.Token
	for field := 0; field < typ.NumField(); field++ {
		f := typ.Field(field)
		name := f.Name
		if field == 0 {
			name = typ.Name() // lexStruct names the first tag's lexer after the struct
		}
		lex, err := lexer.Upgrade(newTagLexer(name, fieldLexerTag(f)))
		assert.NoError(t, err)
		for tok := lex.Next(); !tok.EOF(); tok = lex.Next() {
			tok := *tok
			tok.Pos.Line = field + 1
			want = append(want, tok)
		}
	}

	slex, err := lexStruct(typ)
	assert.NoError(t, err)
	var got []lexer.Token
	for {
		peeked, err := slex.Peek()
		assert.NoError(t, err)
		for i := 0; i < 3; i++ {
			again, err := slex.Peek()
			assert.NoError(t, err)
			assert.Equal(t, *peeked, *again)
		}
		next, err := slex.Next()
		assert.NoError(t, err)
		assert.Equal(t, *peeked, *next)
		if next.EOF() {
			break
		}
		got = append(got, *next)
	}
	assert.Equal(t, want, got)
}

type mhlStmt struct {
	Assign *mhlAssign `parser:"  @@"`
	Call   *mhlCall   `parser:"| @@"`
}

type mhlAssign struct {
	Target string   `parser:"@Ident '='"`
	Values []string `parser:"@Ident ( '+' @Ident )* ';'"`
}

type mhlCall struct {
	Name string   `parser:"@Ident '('"`
	Args []string `parser:"( @Ident ( ',' @Ident )* )? ')' ';'"`
}

type mhlProgram struct {
	Stmts []*mhlStmt `parser:"@@*"`
}

// TestMHLBranchReuseKeepsEveryParse: alternatives that fail after
// consuming tokens, and groups that stop, hand their branches back for
// reuse; every parse, the same parser parsing again included, still comes out
// whole, and a failing one fails the same way each time.
func TestMHLBranchReuseKeepsEveryParse(t *testing.T) {
	p := MustBuild[mhlProgram](UseLookahead(MaxLookahead))
	want := &mhlProgram{Stmts: []*mhlStmt{
		{Assign: &mhlAssign{Target: "a", Values: []string{"b", "c"}}},
		{Call: &mhlCall{Name: "f"}},
		{Call: &mhlCall{Name: "g", Args: []string{"x", "y"}}},
		{Assign: &mhlAssign{Target: "d", Values: []string{"e"}}},
	}}
	for i := 0; i < 3; i++ {
		got, err := p.ParseString("", "a = b + c; f(); g(x, y); d = e;")
		assert.NoError(t, err)
		assert.Equal(t, want, got)
	}
	_, first := p.ParseString("", "a = b; g(x y);")
	assert.Error(t, first)
	for i := 0; i < 2; i++ {
		_, err := p.ParseString("", "a = b; g(x y);")
		assert.EqualError(t, err, first.Error())
	}
}
