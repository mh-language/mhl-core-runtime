package parser

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// actedOn are the types a reflective pass does something with.
var actedOn = []reflect.Type{statementType, exprType, arrayType, objectFieldType.Elem(), argumentType.Elem(), statementSliceType}

// collectActedOn records the address of every value of an actedOn type under
// v, descending either into every exported field (all) or only into
// walkFields.
func collectActedOn(v reflect.Value, all bool, seen map[uintptr]reflect.Type) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			collectActedOn(v.Elem(), all, seen)
		}
	case reflect.Slice:
		if v.Type() == statementSliceType && v.Len() > 0 {
			seen[v.Index(0).Addr().Pointer()] = v.Type()
		}
		for i := 0; i < v.Len(); i++ {
			collectActedOn(v.Index(i), all, seen)
		}
	case reflect.Struct:
		t := v.Type()
		for _, a := range actedOn {
			if t == a && v.CanAddr() {
				seen[v.Addr().Pointer()] = t
			}
		}
		if all {
			for i := 0; i < v.NumField(); i++ {
				if t.Field(i).IsExported() {
					collectActedOn(v.Field(i), all, seen)
				}
			}
			return
		}
		for _, i := range walkFields(t) {
			collectActedOn(v.Field(i), all, seen)
		}
	}
}

func TestWalkFieldsKeepsEveryActedOnType(t *testing.T) {
	for _, a := range actedOn {
		if !mayHoldNode(a, map[reflect.Type]bool{}) {
			t.Errorf("%v: walkFields would skip a field of this type", a)
		}
	}
}

// TestWalkFieldsReachesWhatAFullWalkReaches parses every .mh file of the
// repository and checks that descending only into walkFields reaches every
// node a walk into every exported field reaches.
func TestWalkFieldsReachesWhatAFullWalkReaches(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "sample")); err != nil {
		t.Skip("not inside the mhl-lang repository")
	}
	parsed := 0
	err = filepath.WalkDir(filepath.Join(root, "sample"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".mh" {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		prog, err := Parse(string(raw))
		if err != nil {
			return nil // a sample that must fail to parse
		}
		var p *ast.Program = prog
		full, cached := map[uintptr]reflect.Type{}, map[uintptr]reflect.Type{}
		collectActedOn(reflect.ValueOf(p), true, full)
		collectActedOn(reflect.ValueOf(p), false, cached)
		if !reflect.DeepEqual(full, cached) {
			t.Errorf("%s: a full walk reaches %d nodes, walkFields %d", path, len(full), len(cached))
		}
		parsed++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if parsed < 100 {
		t.Fatalf("parsed only %d samples", parsed)
	}
}
