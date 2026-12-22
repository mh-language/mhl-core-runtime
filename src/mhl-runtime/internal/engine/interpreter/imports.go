package interpreter

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
	"github.com/mh-language/mhl-core-runtime/internal/lang/frontmatter"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

// ResolveImports processes the `import { Names [as Alias] } from "path"`
// declarations at the top level of prog. Each referenced path is resolved
// relative to the directory of file and must exist and parse as a valid .mh
// module; an `import` also requires every named symbol to be declared with
// `export` in that module — including transitively, see below.
//
// Imports are transitive: the module an `import` loads has its own `import`
// declarations resolved *first* (recursively, relative to *its
// own* directory, not file's, and before this file's requested names are
// even checked against it), and the module's entire resolved declaration
// set — not just the requested names — is merged into prog. This is what
// lets a `tool`/`pipeline` depend on another declaration (e.g. a `memory`
// block) from a third file without every importer of that tool needing to
// know or separately `import` the dependency: a tool method body resolves a
// name like `FeatureStoreMemory.get(...)` by a flat scan over prog.Decls at
// run time (findMemory, memory_ops.go — the same flat-namespace lookup
// findTool/findAgent/findPrompt all use), so it has to actually be *there*,
// however it arrived. It's also what lets a file re-export something it
// only itself `import`ed, with no `export` of its own repeating the name: since
// the merged-in declaration is the original AST node from wherever it was
// first declared, its Export bit still reads true, so a third file's own
// `import {Name} from "that-file.mh"` finds it too — resolving that file's own
// imports before checking is what makes the name resolvable there at all.
// `export` still gates what any file may request by name via `import {Name}`
// — nothing bypasses that check, it's just no longer evaluated against an
// only-partially-resolved module. A `test` block never rides along
// (mergeableDecl below excludes it): merging one in would make `mhl test`
// on the importer silently run a suite that belongs to a different file.
func ResolveImports(file string, prog *ast.Program) error {
	return ResolveImportsCached(file, prog, nil)
}

// ImportCache shares fully-resolved modules across several
// ResolveImportsCached calls, so a directory of entry files that all import
// the same modules (execsvc.Load) reads and parses each of those modules once
// instead of once per entry file. A nil *ImportCache disables sharing.
//
// Only modules from an acyclic resolution are shared: an acyclic module's
// resolved declaration set depends on nothing but its own file and its
// imports, so every importer would rebuild an identical one. A call that hits
// an import cycle keeps its modules to itself, since their content then
// depends on which file the traversal entered the cycle from. Entry files are
// never shared either — ResolveImportsCached's prog is the caller's, and gets
// resolvePartials applied to it.
//
// Not safe for concurrent use.
type ImportCache struct {
	modules map[string]*ast.Program
	// parsed holds modules a caller already parsed (Preload), not yet
	// resolved; the first resolution that imports one takes it from here
	// instead of reading the file again.
	parsed map[string]*ast.Program
	// read is how every imported module, `prompt ... from`, `skill ... from`
	// and `schema ... from` file is read: os.ReadFile, or an fs.FS
	// (NewImportCacheFS).
	read func(name string) ([]byte, error)
	// parse is how an imported module is parsed: parser.ParseCached for the
	// disk, parser.Parse for an fs.FS, whose program must stay in memory.
	parse func(path, source string) (*ast.Program, error)
}

// NewImportCache returns an empty ImportCache that reads from the disk.
func NewImportCache() *ImportCache {
	return &ImportCache{modules: map[string]*ast.Program{}, parsed: map[string]*ast.Program{}, read: os.ReadFile, parse: parser.ParseCached}
}

// NewImportCacheFS returns an empty ImportCache that reads every file from
// fsys instead of the disk — an encrypted workflows pack held only in memory
// (`mhl serve mcp --workflows-pack`). fsys stands in for the directory root:
// file paths keep their on-disk form (root joined with the relative path), so
// error messages, cache keys and a schema's path all name where the file sits
// under root, and only the read goes to fsys. A path outside root is not in
// fsys and fails to resolve; nothing falls back to the disk.
func NewImportCacheFS(root string, fsys fs.FS) (*ImportCache, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	c := NewImportCache()
	c.read = func(name string) ([]byte, error) {
		full, err := filepath.Abs(name)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(abs, full)
		if err != nil || !filepath.IsLocal(rel) {
			return nil, fmt.Errorf("%s: outside the workflows pack", name)
		}
		return fs.ReadFile(fsys, filepath.ToSlash(rel))
	}
	c.parse = parseOnly
	return c, nil
}

// parseOnly is parser.Parse with parser.ParseCached's signature.
func parseOnly(_, source string) (*ast.Program, error) { return parser.Parse(source) }

// Preload hands the cache prog, the freshly parsed, not yet import-resolved
// content of file — for a caller that has parsed a whole directory already
// (execsvc.LoadFiles). The first resolution that imports file takes
// ownership of prog (resolving its imports in place) rather than reading and
// parsing file again, so prog must not be used elsewhere. A resolution that
// hits an import cycle keeps what it took to itself, as with any module, and
// a later import of file then reads it from disk.
func (c *ImportCache) Preload(file string, prog *ast.Program) {
	key := file
	if abs, err := filepath.Abs(file); err == nil {
		key = abs
	}
	c.parsed[key] = prog
}

// ResolveImportsCached is ResolveImports, reusing (and adding to) the modules
// in cache — see ImportCache.
func ResolveImportsCached(file string, prog *ast.Program, cache *ImportCache) error {
	prog.AliasMap()
	key := file
	if abs, err := filepath.Abs(file); err == nil {
		key = abs
	}
	// Seeding the set with the entry file itself closes the same cycle
	// guard around it that every other module gets: if something it
	// (transitively) uses `use`s it back, that lookup finds prog — instead
	// of loadModule-ing and recursing into file all over again, forever.
	set := &moduleSet{
		local:      map[string]*ast.Program{key: prog},
		inProgress: map[string]bool{key: true},
		read:       os.ReadFile,
		parse:      parser.ParseCached,
	}
	if cache != nil {
		set.shared = cache.modules
		set.parsed = cache.parsed
		set.read = cache.read
		set.parse = cache.parse
	}
	if err := resolveImports(file, prog, set); err != nil {
		return err
	}
	if cache != nil && !set.cyclic {
		for k, m := range set.local {
			if k != key {
				cache.modules[k] = m
			}
		}
	}
	// Every import (named or whole-file) is resolved by now, so every
	// `partial` fragment a whole-file `import "..."` pulled in is sitting in
	// prog.Decls alongside the declaration that imported it — collapse them
	// into one Pipeline per Name+Kind before anything downstream (starting
	// with runtime.FindPipeline/PipelineFromAST) looks at prog.Decls.
	return resolvePartials(prog)
}

// moduleSet is the module cache one ResolveImportsCached call resolves
// against: what this call loaded itself (local, seeded with the entry file),
// falling back to modules shared by earlier calls (shared, possibly nil).
type moduleSet struct {
	local  map[string]*ast.Program
	shared map[string]*ast.Program
	// inProgress holds every module whose own imports are still being
	// resolved; a lookup that lands on one is an import cycle.
	inProgress map[string]bool
	cyclic     bool
	// parsed is ImportCache.parsed (possibly nil): already-parsed modules a
	// miss takes instead of calling loadModule.
	parsed map[string]*ast.Program
	// read is ImportCache.read, or os.ReadFile without a cache.
	read func(name string) ([]byte, error)
	// parse is ImportCache.parse, or parser.ParseCached without a cache.
	parse func(path, source string) (*ast.Program, error)
}

// load returns the module at key, parsed but not yet resolved: a preloaded
// one if there is one (taken, so no other resolution reuses its AST), else
// read from disk.
func (s *moduleSet) load(key, dir, path string) (*ast.Program, error) {
	if m, ok := s.parsed[key]; ok {
		delete(s.parsed, key)
		return m, nil
	}
	return loadModule(s.read, s.parse, dir, path)
}

func (s *moduleSet) get(key string) (*ast.Program, bool) {
	if m, ok := s.local[key]; ok {
		if s.inProgress[key] {
			s.cyclic = true
		}
		return m, true
	}
	m, ok := s.shared[key]
	return m, ok
}

// resolveImports is ResolveImports' recursive core. resolved caches every
// module reached so far, keyed by absolute path ("./a.mh" and "../x/a.mh"
// from different directories still dedupe to the same key) — a module is
// loaded and recursively resolved *once* per top-level ResolveImports call,
// no matter how many different files `use` something from it (a diamond
// dependency), so every one of them sees the same, fully-merged
// declaration set rather than some seeing a partial one depending on
// resolution order. The cache entry is recorded *before* recursing into
// that module's own imports, which is what stops a cyclic chain (A uses B
// uses A) from recursing forever — the same shape
// maxStepVisits/maxLoopIterations guard elsewhere in this codebase, just
// for the import graph instead of control flow; a name that only becomes
// resolvable via the cycle's own not-yet-finished side simply won't be
// found, the same inherent limit any circular-dependency graph has.
func resolveImports(file string, prog *ast.Program, resolved *moduleSet) error {
	prog.AliasMap()
	dir := filepath.Dir(file)
	// Built on the first import only: the dedup checks below would
	// otherwise rescan prog.Decls once per merged declaration (quadratic in
	// the size of the import closure).
	var present *declIndex
	for _, decl := range prog.Decls {
		switch {
		case decl.Prompt != nil && (decl.Prompt.Source != "" || len(decl.Prompt.Variants) > 0):
			if err := loadPromptSources(resolved.read, dir, decl.Prompt); err != nil {
				return err
			}
		case decl.Skill != nil && decl.Skill.Source != "":
			fm, content, err := loadSkillSource(resolved.read, dir, decl.Skill.Source)
			if err != nil {
				return fmt.Errorf("skill %q from %q: %w", decl.Skill.Name, decl.Skill.Source, err)
			}
			decl.Skill.Frontmatter = fm
			decl.Skill.Content = content
		case decl.Schema != nil:
			if err := decl.Schema.LoadWith(resolved.read, dir); err != nil {
				return fmt.Errorf("schema %q from %q: %w", decl.Schema.Name, decl.Schema.Source, err)
			}
		case decl.Import != nil:
			label := importLabel(decl.Import)
			modulePath := filepath.Join(dir, decl.Import.Path)
			key := modulePath
			if abs, err := filepath.Abs(modulePath); err == nil {
				key = abs
			}

			module, ok := resolved.get(key)
			if !ok {
				var err error
				module, err = resolved.load(key, dir, decl.Import.Path)
				if err != nil {
					return fmt.Errorf("%s: %w", label, err)
				}
				resolved.local[key] = module
				resolved.inProgress[key] = true
				if err := resolveImports(modulePath, module, resolved); err != nil {
					return fmt.Errorf("%s: %w", label, err)
				}
				delete(resolved.inProgress, key)
			}

			if err := mergeAliases(prog, module.AliasMap()); err != nil {
				return fmt.Errorf("%s: %w", label, err)
			}
			for _, item := range decl.Import.Items {
				if _, ok := findExport(module, item.Name); !ok {
					return fmt.Errorf("%s: %q is not exported", label, item.Name)
				}
				if item.Alias != "" {
					if err := addAlias(prog, item.Alias, item.Name); err != nil {
						return fmt.Errorf("%s: %w", label, err)
					}
				}
			}

			if present == nil {
				present = newDeclIndex(prog.Decls)
			}
			for _, imported := range module.Decls {
				kind, name, ok := mergeableDecl(imported)
				if !ok {
					continue
				}
				// A `partial` pipeline/workflow fragment is deliberately
				// allowed to share (kind, name) with another declaration —
				// that's the whole point, they're merged by resolvePartials
				// right after every import is resolved. declPresent's
				// name-based dedup would otherwise silently drop the very
				// fragment a whole-file `import` exists to pull in, so a
				// partial fragment is deduped by object identity instead —
				// still closing a true diamond (the same fragment reached
				// through two different import paths, same *ast.Pipeline
				// since loadModule caches per path), without discarding a
				// distinct fragment that just happens to share a name.
				if imported.Pipeline != nil && imported.Pipeline.Partial {
					if present.hasFragment(imported.Pipeline) {
						continue
					}
					prog.Decls = append(prog.Decls, imported)
					present.add(imported)
					continue
				}
				if present.has(kind, name) {
					continue
				}
				if imported.Tool != nil {
					imported.Tool.Imported = true
				}
				prog.Decls = append(prog.Decls, imported)
				present.add(imported)
			}
		}
	}
	return nil
}

// importLabel formats an `import` declaration for an error message: `import
// {A, B} from "path"` for the named form, `import "path"` for the bare
// whole-file form (Import.IsWhole).
func importLabel(imp *ast.Import) string {
	if imp.IsWhole() {
		return fmt.Sprintf("import %q", imp.Path)
	}
	return fmt.Sprintf("import {%s} from %q", strings.Join(imp.Names(), ", "), imp.Path)
}

// addAlias records one source-level alias and rejects an ambiguous binding.
// Repeating the same alias for the same declaration is harmless, which keeps
// diamond-shaped import graphs deterministic.
func addAlias(prog *ast.Program, alias, name string) error {
	aliases := prog.AliasMap()
	if existing, ok := aliases[alias]; ok {
		if existing == name {
			return nil
		}
		return fmt.Errorf("alias %q already refers to %q", alias, existing)
	}
	aliases[alias] = name
	return nil
}

func mergeAliases(dst *ast.Program, aliases map[string]string) error {
	for alias, name := range aliases {
		if err := addAlias(dst, alias, name); err != nil {
			return err
		}
	}
	return nil
}

// resolveName maps a local alias to the declaration name used by the
// flattened AST. Names without an alias are returned unchanged.
func resolveName(prog *ast.Program, name string) string {
	if prog == nil {
		return name
	}
	aliases := prog.AliasMap()
	seen := map[string]bool{}
	for {
		if seen[name] {
			return name
		}
		seen[name] = true
		resolved, ok := aliases[name]
		if !ok {
			return name
		}
		name = resolved
	}
}

// mergeableDecl reports whether decl is a kind that belongs in another
// program's Decls once its module is used at all, plus a (kind, name) pair
// stable enough to dedupe on. Import wrappers carry nothing worth
// keeping once resolved, and Test blocks belong only to the file that
// declared them — see ResolveImports' doc comment for why both are
// excluded.
func mergeableDecl(decl *ast.Declaration) (kind, name string, ok bool) {
	switch {
	case decl.Prompt != nil:
		return "prompt", decl.Prompt.Name, true
	case decl.Skill != nil:
		return "skill", decl.Skill.Name, true
	case decl.Schema != nil:
		return "schema", decl.Schema.Name, true
	case decl.Alias != nil:
		return "pipeline", decl.Alias.Name, true
	case decl.Extension != nil:
		return "extension:" + decl.Extension.Kind, decl.Extension.Name, true
	case decl.Agent != nil:
		return "agent", decl.Agent.Name, true
	case decl.Router != nil:
		return "router", decl.Router.Name, true
	case decl.Memory != nil:
		return "memory", decl.Memory.Name, true
	case decl.Tool != nil:
		return "tool", decl.Tool.Name, true
	case decl.Pipeline != nil:
		return "pipeline", decl.Pipeline.Name, true
	case decl.Type != nil:
		return "type", decl.Type.Name, true
	case decl.Enum != nil:
		return "enum", decl.Enum.Name, true
	case decl.Limits != nil:
		return "limits", decl.Limits.Name, true
	default:
		return "", "", false
	}
}

// declIndex indexes a program's Decls for the import merge's dedup checks,
// kept in step with every declaration appended after it is built.
type declIndex struct {
	names map[string]bool
	frags map[*ast.Pipeline]bool
}

func newDeclIndex(decls []*ast.Declaration) *declIndex {
	idx := &declIndex{names: map[string]bool{}, frags: map[*ast.Pipeline]bool{}}
	for _, d := range decls {
		idx.add(d)
	}
	return idx
}

func (idx *declIndex) add(d *ast.Declaration) {
	if kind, name, ok := mergeableDecl(d); ok {
		idx.names[kind+"\x00"+name] = true
	}
	if d.Pipeline != nil {
		idx.frags[d.Pipeline] = true
	}
}

// has reports whether the program already has a mergeable declaration with
// this exact (kind, name) — a diamond dependency (two different `import`s
// eventually pulling in the same module) would otherwise append the same
// declaration twice; harmless for the flat-scan lookups that read it, but
// pointless bloat.
func (idx *declIndex) has(kind, name string) bool {
	return idx.names[kind+"\x00"+name]
}

// hasFragment is has' counterpart for a `partial` pipeline/workflow
// fragment: identity, not (kind, name), since two distinct fragments are
// expected to share a name (that's the whole point — resolvePartials merges
// them), and only the exact same *ast.Pipeline reached twice (a true diamond
// import) should be deduped.
func (idx *declIndex) hasFragment(frag *ast.Pipeline) bool {
	return idx.frags[frag]
}

// loadModule reads (via read) and parses (via parse) the .mh file at path,
// resolved relative to dir.
func loadModule(read func(string) ([]byte, error), parse func(path, source string) (*ast.Program, error), dir, path string) (*ast.Program, error) {
	full := filepath.Join(dir, path)
	src, err := read(full)
	if err != nil {
		return nil, err
	}
	module, err := parse(full, string(src))
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", full, err)
	}
	return module, nil
}

// loadPromptSources loads every file-sourced body of p: the default (Source)
// and each `for` variant arm declared `from "path"`, all resolved relative to
// dir. Each loaded body replaces that arm's Body and fills its Frontmatter.
func loadPromptSources(read func(string) ([]byte, error), dir string, p *ast.Prompt) error {
	if p.Source != "" {
		fm, text, err := loadPromptSource(read, dir, p.Source)
		if err != nil {
			return fmt.Errorf("prompt %q from %q: %w", p.Name, p.Source, err)
		}
		p.Frontmatter = fm
		p.Body = ast.NewMultilineStringExpr(text)
	}
	for _, v := range p.Variants {
		if v.Source == "" {
			continue
		}
		fm, text, err := loadPromptSource(read, dir, v.Source)
		if err != nil {
			return fmt.Errorf("prompt %q (for %q) from %q: %w", p.Name, v.Pattern, v.Source, err)
		}
		v.Frontmatter = fm
		v.Body = ast.NewMultilineStringExpr(text)
	}
	return nil
}

// loadPromptSource reads the file at path, resolved relative to dir, for a
// `prompt ... from "path"` declaration: an optional leading frontmatter
// block (any flat keys — unlike a skill, none is required) plus the
// remaining body. frontmatter.Parse's trailing TrimSpace mirrors
// trimMultiline's treatment of an inline """...""" body (internal/lang/parser/parser.go)
// so a file-sourced and an inline-sourced prompt body are indistinguishable
// from here on.
func loadPromptSource(read func(string) ([]byte, error), dir, path string) (map[string]any, string, error) {
	full := filepath.Join(dir, path)
	src, err := read(full)
	if err != nil {
		return nil, "", err
	}
	return frontmatter.Parse(string(src))
}

// maxSkillSourceSize caps a skill's SKILL.md file — generous for
// hand-written instructions while catching an accidental huge file (e.g. a
// binary asset pointed at by mistake). Revisit as a configurable limit if
// this proves insufficient in practice.
const maxSkillSourceSize = 64 * 1024

// loadSkillSource reads and parses the SKILL.md file at path, resolved
// relative to dir, for a `skill ... from "path"` declaration: frontmatter
// (name/description required) plus the remaining Markdown content.
func loadSkillSource(read func(string) ([]byte, error), dir, path string) (map[string]any, string, error) {
	full := filepath.Join(dir, path)
	src, err := read(full)
	if err != nil {
		return nil, "", err
	}
	if len(src) > maxSkillSourceSize {
		return nil, "", fmt.Errorf("%d bytes exceeds the %d byte limit", len(src), maxSkillSourceSize)
	}
	fm, content, err := frontmatter.Parse(string(src))
	if err != nil {
		return nil, "", err
	}
	if err := frontmatter.RequireKeys(fm, "name", "description"); err != nil {
		return nil, "", err
	}
	return fm, content, nil
}

// findExport returns the declaration in module exporting name, if any.
func findExport(module *ast.Program, name string) (*ast.Declaration, bool) {
	for _, decl := range module.Decls {
		if !decl.Export {
			continue
		}
		switch {
		case decl.Agent != nil && decl.Agent.Name == name:
			return decl, true
		case decl.Router != nil && decl.Router.Name == name:
			return decl, true
		case decl.Extension != nil && decl.Extension.Name == name:
			return decl, true
		case decl.Memory != nil && decl.Memory.Name == name:
			return decl, true
		case decl.Tool != nil && decl.Tool.Name == name:
			return decl, true
		case decl.Pipeline != nil && decl.Pipeline.Name == name:
			return decl, true
		case decl.Prompt != nil && decl.Prompt.Name == name:
			return decl, true
		case decl.Skill != nil && decl.Skill.Name == name:
			return decl, true
		case decl.Schema != nil && decl.Schema.Name == name:
			return decl, true
		case decl.Alias != nil && decl.Alias.Name == name:
			return decl, true
		case decl.Type != nil && decl.Type.Name == name:
			return decl, true
		case decl.Enum != nil && decl.Enum.Name == name:
			return decl, true
		case decl.Limits != nil && decl.Limits.Name == name:
			return decl, true
		}
	}
	return nil, false
}
