# syntax

Examples of mhl's expression and statement syntax — the parts of the language you'd use
inside any `test`, `tool` method body, or pipeline `step`, independent of any specific
feature (agents, memory, prompts, ...). Every example is a self-verifying `mhl test` file:
run it with `mhl test sample/syntax/<topic>/<file>.mh`, or a whole topic with
`mhl test sample/syntax/<topic>`.

- [array_collection_ops/](array_collection_ops/README.md) — `.append()`, `.join()`,
  `.unique()`, `.equals()`/`.deep_equal()`
- [array_statements/](array_statements/README.md) — array literals, indexing, mutation,
  concatenation, slicing
- [compound_assignment/](compound_assignment/README.md) — the `+=` operator for arrays,
  numbers and strings
- [concatenation/](concatenation/README.md) — string `+` and `${...}` interpolation
- [const_declaration/](const_declaration/README.md) — `const` single-assignment bindings
- [destructuring/](destructuring/README.md) — `var {a, b: n} = r`, `{a} = r`,
  `self.{a} = r`: several fields of one object in one statement
- [conditional_statements/](conditional_statements/README.md) — `if`/`else` as expression and
  as statement
- [conditional_symbols/](conditional_symbols/README.md) — comparison operators
- [enum_and_match/](enum_and_match/README.md) — `enum` named constants and the `match`
  expression
- [extension_declaration/](extension_declaration/README.md) — `extension <kind> <Name> { ... }`
  declaring a use of a built-in (`mcp`/`a2a`) or installed extension
- [higher_order_array/](higher_order_array/README.md) — `.filter()`, `.find()`, `.sort_by()`,
  `.map()`, `.reduce()`, `.any()`, `.all()`
- [logical_operations/](logical_operations/README.md) — `&&` and `||`
- [looping_constructs/](looping_constructs/README.md) — `for (var x in items) { ... }`
- [math_operations/](math_operations/README.md) — arithmetic on the `number` type
- [object_property_access/](object_property_access/README.md) — object literals, `.key` and
  dynamic `[key]` access
- [optional_access/](optional_access/README.md) — the `?.` optional member operator and the
  `??` null-coalescing operator
- [param_defaults/](param_defaults/README.md) — default values for `tool` method, lambda and
  `prompt` parameters (`greeting: string = "Hello"`)
- [pipeline_vs_workflow/](pipeline_vs_workflow/README.md) — `pipeline` (linear) vs `workflow`
  (`goto`-capable), including `goto match` for static step dispatch
- [refined_strings/](refined_strings/README.md) — `path`, `url`, `datetime` and `date`, strings
  that say what they hold, and `int`, a whole number
- [shorthand/](shorthand/README.md) — `{artifact, path}` object fields and `f(name:)`
  named arguments
- [source_extension/](source_extension/README.md) — `.mh` is the source extension; `.mhl` is
  an accepted alias
- [stages/](stages/README.md) — named phases: a `partial` fragment's header
  `stage Name`; `goto Name` enters one at its first member; stages with typed gates
- [string_methods/](string_methods/README.md) — built-in string methods
- [type_alias/](type_alias/README.md) — `type X = <TypeExpr>` named aliases for the type
  vocabulary
- [type_introspection/](type_introspection/README.md) — `type_of()` and the `is_*` predicates
- [tool_scope/](tool_scope/README.md) — `const` and `var` declarations shared by methods of one `tool` call
- [value_vs_ref/](value_vs_ref/README.md) — objects/arrays are values (copied); `ref { ... }`
  objects are shared and keep their identity across a resume
