package parser

import (
	"reflect"

	"github.com/alecthomas/participle/v2"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// malformedSpawnMessage is the parse error for a `spawn` statement whose
// header does not match the grammar.
const malformedSpawnMessage = "malformed spawn statement: expected `spawn <name> [concurrency <N>] = <Agent>.run(...) [for <item> in <items>]`, where N is a positive integer literal"

// checkMalformedSpawn rejects a statement that is nothing but the bare
// identifier `spawn`. That is what a `spawn` line whose header does not
// match ast.SpawnStmt — `spawn xs concurrency env("N") = A.run(...)`,
// `spawn xs concurency 2 = ...` — parses into: the SpawnStmt alternative
// fails, and since the lexer elides newlines the rest of the line is
// re-read as several statements (`spawn`, `xs`, `concurrency`,
// `env("N") = A.run(...)`). That parse succeeds, and the program then
// fails somewhere unrelated — "assignment target must be a variable",
// "undefined variable \"spawn\"". A lone `spawn` does nothing even where
// it does name a variable, so making it a parse error costs nothing and
// points at the actual line. checkAmbiguousBareReturn handles the
// return/break counterpart of this newline-elision problem.
//
// It walks the whole tree by reflection, like checkSpreadPlacement, so a
// statement position added to the grammar later is covered too.
func checkMalformedSpawn(root any) error {
	return walkMalformedSpawn(reflect.ValueOf(root))
}

func walkMalformedSpawn(v reflect.Value) error {
	switch v.Kind() {
	case reflect.Ptr, reflect.Interface:
		if v.IsNil() {
			return nil
		}
		return walkMalformedSpawn(v.Elem())
	case reflect.Slice:
		for i := 0; i < v.Len(); i++ {
			if err := walkMalformedSpawn(v.Index(i)); err != nil {
				return err
			}
		}
	case reflect.Struct:
		t := v.Type()
		if t == statementType {
			st := v.Addr().Interface().(*ast.Statement)
			if st.Expr != nil {
				if name, ok := ast.IdentValue(st.Expr.Expr); ok && name == "spawn" {
					return participle.Errorf(st.Pos, malformedSpawnMessage)
				}
			}
		}
		for i := 0; i < v.NumField(); i++ {
			if t.Field(i).PkgPath != "" {
				continue
			}
			if err := walkMalformedSpawn(v.Field(i)); err != nil {
				return err
			}
		}
	}
	return nil
}
