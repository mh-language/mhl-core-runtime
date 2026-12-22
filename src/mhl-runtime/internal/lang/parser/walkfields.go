package parser

import (
	"reflect"
	"sync"
)

// walkFields lists, by index, the fields of struct type t that the
// reflective passes over a parsed tree (expandShorthand, expandDestructure,
// attachGateDocs, checkSpreadPlacement, checkMalformedSpawn) descend into:
// the exported ones whose type can hold a pointer, a slice, an interface or
// a struct. A field that cannot — a string, a number, a *string, a
// lexer.Position — holds no node any of them acts on, so skipping it changes
// nothing they do; it only spares them the walk and the reflect.Type.Field
// call per field and per node that made them a third of a parse.
//
// The list is computed once per type and kept: the AST's types are fixed,
// and Parse may run on several goroutines at once (the LSP, the servers).
func walkFields(t reflect.Type) []int {
	if f, ok := walkFieldCache.Load(t); ok {
		return f.([]int)
	}
	walkFieldMu.Lock()
	defer walkFieldMu.Unlock()
	return computeWalkFields(t, map[reflect.Type]bool{})
}

var (
	walkFieldCache sync.Map // reflect.Type → []int
	walkFieldMu    sync.Mutex
)

func computeWalkFields(t reflect.Type, visiting map[reflect.Type]bool) []int {
	if f, ok := walkFieldCache.Load(t); ok {
		return f.([]int)
	}
	visiting[t] = true
	fields := []int{}
	for i := 0; i < t.NumField(); i++ {
		if f := t.Field(i); f.IsExported() && mayHoldNode(f.Type, visiting) {
			fields = append(fields, i)
		}
	}
	walkFieldCache.Store(t, fields)
	return fields
}

// mayHoldNode reports whether a value of type t can hold a struct a pass
// acts on. A struct already being computed counts as one: a type that
// refers back to itself is walked, as it was before this cache.
func mayHoldNode(t reflect.Type, visiting map[reflect.Type]bool) bool {
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice:
		return mayHoldNode(t.Elem(), visiting)
	case reflect.Interface:
		return true
	case reflect.Struct:
		return visiting[t] || len(computeWalkFields(t, visiting)) > 0
	}
	return false
}
