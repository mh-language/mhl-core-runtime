package external

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
	"github.com/mh-language/mhl-core-runtime/internal/lang/mhfile"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

// Manifest is a parsed extension.json. It is the static description of an
// installed external extension — read by lint and the LSP without ever
// spawning the process, and by the host to know what to run and what the
// extension is allowed to do.
type Manifest struct {
	// dir is the directory the manifest was loaded from; Executable is
	// resolved relative to it. manifestPath is the file itself.
	dir          string
	manifestPath string

	ID         string   `json:"id"`
	Version    string   `json:"version"`
	APIVersion string   `json:"api_version"`
	Executable string   `json:"executable"`
	Args       []string `json:"args,omitempty"`
	Env        []string `json:"env,omitempty"` // extra KEY=VALUE entries; the ambient environment is NOT inherited
	// Declares is the inline per-kind description. Provide this OR
	// DeclarationsFile, not both. `[{ "kind": "crm" }]` alone is enough —
	// properties/methods within each entry are optional ("debug symbols").
	Declares []extension.DeclarationSpec `json:"declarations,omitempty"`
	// DeclarationsFile is a path (relative to the manifest) to a sidecar
	// holding the declarations array — the "portable symbols" form, so the
	// SDK can regenerate the list without editing the manifest. JSON or
	// native mhl object/array syntax, chosen by the file's extension
	// (".mh"/".mhl" route through the mhl parser; anything else is read as JSON).
	DeclarationsFile string      `json:"declarations_file,omitempty"`
	Perms            Permissions `json:"permissions"`
}

// Permissions is the capability surface an extension declares it needs. The
// host enforces Secrets (secret.resolve) and Environment (what the process is
// started with); Network, Subprocess and Filesystem are advisory, for an
// external policy layer or a future OS sandbox.
type Permissions struct {
	Network    []string `json:"network,omitempty"`
	Secrets    []string `json:"secrets,omitempty"`
	Subprocess bool     `json:"subprocess,omitempty"`
	Filesystem []string `json:"filesystem,omitempty"`
	// Environment names the host environment variables the extension process
	// inherits ("*" = all of them). Without it the process gets none: only
	// MHL_EXTENSION_API, MHL_EXTENSION_ID and the manifest's own "env". An
	// extension that starts other programs — an MCP client launching a stdio
	// server — typically needs at least PATH. Inherited values are not
	// registered for redaction; a credential should still go through
	// secret.resolve.
	Environment []string `json:"environment,omitempty"`
}

// ManifestFilenames lists the accepted manifest filenames, in the order
// callers should prefer to find/scaffold them: "extension.json" (id +
// permissions, usually paired with a separate declarations sidecar) and
// "extension.mh" (a single-file `extensible ... { manifest: {...} ... }`
// declaration carrying both), or "extension.mhl", the same file under the
// ".mhl" alias extension (mhfile.Extensions). Any may be passed to
// LoadManifest directly — it dispatches on the extension.
var ManifestFilenames = []string{"extension.json", "extension.mh", "extension.mhl"}

// FindManifestFile returns the path to whichever of ManifestFilenames exists
// directly inside dir, preferring the earliest when several are present.
// ok is false when dir has none of them.
func FindManifestFile(dir string) (path string, ok bool) {
	for _, name := range ManifestFilenames {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err == nil {
			return p, true
		}
	}
	return "", false
}

// LoadManifest reads and validates the extension manifest at path: an
// extension.json (pulling in a sidecar declarations file if it names one),
// or — when path ends in ".mh" or ".mhl" — a single-file `extensible <Name> kind
// "<kind>" { manifest: {...} properties: {...} <methods> }` declaration that
// carries the manifest and its declarations together (see extensible.go).
func LoadManifest(path string) (*Manifest, error) {
	if mhfile.Is(strings.ToLower(path)) {
		return loadExtensibleManifest(path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("extension manifest %s: %w", path, err)
	}
	m.dir = filepath.Dir(path)
	m.manifestPath = path

	if m.DeclarationsFile != "" {
		if len(m.Declares) > 0 {
			return nil, fmt.Errorf("extension manifest %s: set \"declarations\" or \"declarations_file\", not both", path)
		}
		declPath := m.DeclarationsFile
		if !filepath.IsAbs(declPath) {
			declPath = filepath.Join(m.dir, declPath)
		}
		specs, err := loadDeclarationsFile(declPath)
		if err != nil {
			return nil, fmt.Errorf("extension manifest %s: %w", path, err)
		}
		m.Declares = specs
	}

	if err := m.validate(); err != nil {
		return nil, fmt.Errorf("extension manifest %s: %w", path, err)
	}
	return &m, nil
}

// loadDeclarationsFile reads a sidecar holding the declarations, as either
// JSON (the historical format) or `.mh` (native mhl object/array literal
// syntax, routed by file extension). Either format accepts a bare array
// (`[{ kind: ... }]`) or an object wrapping one (`{ declarations: [ ... ] }`),
// so a file produced by `mhl extension package` and one hand-written both
// work.
func loadDeclarationsFile(path string) ([]extension.DeclarationSpec, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("declarations_file: %w", err)
	}
	if mhfile.Is(strings.ToLower(path)) {
		return parseDeclarationsMHL(path, raw)
	}
	var specs []extension.DeclarationSpec
	if err := json.Unmarshal(raw, &specs); err == nil {
		return specs, nil
	}
	var wrapper struct {
		Declarations []extension.DeclarationSpec `json:"declarations"`
	}
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		return nil, fmt.Errorf("declarations_file %s: not a declarations array or { \"declarations\": [...] } object", path)
	}
	return wrapper.Declarations, nil
}

// parseDeclarationsMHL reads a declarations_file written in native mhl
// syntax: a bare array literal (`[{ kind: "cache", ... }]`) or an object
// wrapping one (`{ declarations: [ ... ] }`), mirroring the two shapes the
// JSON sidecar accepts. The literal is read via ast.LiteralValue — plain
// data only, no expression evaluation — then round-tripped through
// encoding/json into []extension.DeclarationSpec so both formats share one
// decoding of the DeclarationSpec/PropertySpec/MethodSpec shape.
func parseDeclarationsMHL(path string, raw []byte) ([]extension.DeclarationSpec, error) {
	expr, err := parser.ParseExpr(string(raw))
	if err != nil {
		return nil, fmt.Errorf("declarations_file %s: %w", path, err)
	}
	value, ok := ast.LiteralValue(expr)
	if !ok {
		return nil, fmt.Errorf("declarations_file %s: must be a literal array or object, e.g. [ { kind: \"...\" } ]", path)
	}
	if obj, isObj := value.(map[string]any); isObj {
		value = obj["declarations"]
	}
	items, isArray := value.([]any)
	if !isArray {
		return nil, fmt.Errorf("declarations_file %s: not a declarations array or { declarations: [...] } object", path)
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return nil, fmt.Errorf("declarations_file %s: %w", path, err)
	}
	var specs []extension.DeclarationSpec
	if err := json.Unmarshal(encoded, &specs); err != nil {
		return nil, fmt.Errorf("declarations_file %s: %w", path, err)
	}
	return specs, nil
}

func (m *Manifest) validate() error {
	if m.ID == "" {
		return fmt.Errorf("missing \"id\"")
	}
	if m.APIVersion == "" {
		return fmt.Errorf("missing \"api_version\"")
	}
	if m.APIVersion != APIVersion {
		return fmt.Errorf("api_version %q is not supported by this runtime (wants %q)", m.APIVersion, APIVersion)
	}
	if m.Executable == "" {
		return fmt.Errorf("missing \"executable\"")
	}
	// Routing is the only hard requirement: at least one kind, each named.
	// Everything else in a declaration (properties, methods) is optional
	// tooling metadata.
	if len(m.Declares) == 0 {
		return fmt.Errorf("declares no kinds (need \"declarations\" or \"declarations_file\" with at least one { \"kind\": ... })")
	}
	for _, name := range m.Perms.Environment {
		if name == "" || strings.ContainsAny(name, "=\x00") {
			return fmt.Errorf("permissions.environment: %q is not a variable name", name)
		}
	}
	seen := map[string]bool{}
	for i, d := range m.Declares {
		if d.Kind == "" {
			return fmt.Errorf("declarations[%d] has an empty kind", i)
		}
		if seen[d.Kind] {
			return fmt.Errorf("kind %q is declared twice", d.Kind)
		}
		seen[d.Kind] = true
	}
	return nil
}

// launchEnv is the environment the extension process runs with: the host
// variables permissions.environment names, then two fixed vars, then the
// manifest's own "env" (later entries win, so neither an inherited variable
// nor the manifest can be shadowed by the one before it). Nothing else of the
// ambient environment is inherited — no secret reaches the process except
// through secret.resolve or a variable the manifest explicitly asked for.
func (m *Manifest) launchEnv() []string {
	env := m.inheritedEnv()
	env = append(env,
		"MHL_EXTENSION_API="+APIVersion,
		"MHL_EXTENSION_ID="+m.ID,
	)
	return append(env, m.Env...)
}

// inheritedEnv returns the KEY=VALUE pairs of the host environment the
// manifest's permissions.environment allows: every variable for "*", else
// each named one that is set.
func (m *Manifest) inheritedEnv() []string {
	if slices.Contains(m.Perms.Environment, "*") {
		return os.Environ()
	}
	var out []string
	for _, name := range m.Perms.Environment {
		if v, ok := os.LookupEnv(name); ok {
			out = append(out, name+"="+v)
		}
	}
	return out
}

// ExecutablePath is the absolute path to the extension binary for the running
// host. A manifest ships either a single "executable", or — for a
// multi-platform package — one file per platform named
// "<executable>-<goos>-<goarch>" ("…​.exe" on Windows) in the same directory.
// The plain name is tried first, the host-suffixed name second; if neither is
// on disk the plain path is returned anyway (the caller surfaces the open
// error), preserving the historical contract.
func (m *Manifest) ExecutablePath() string {
	if filepath.IsAbs(m.Executable) {
		return m.Executable
	}
	rel := m.executableRel(runtime.GOOS, runtime.GOARCH)
	if rel == "" {
		rel = m.Executable
	}
	return filepath.Join(m.dir, rel)
}

// executableRel returns the manifest-relative path to the binary for
// goos/goarch that actually exists on disk: the plain "executable", else the
// "<executable>-<goos>-<goarch>" convention. "" when neither is present. An
// absolute "executable", or a manifest with no directory context, is returned
// as given (the historical contract — nothing to look up).
func (m *Manifest) executableRel(goos, goarch string) string {
	if m.Executable == "" {
		return ""
	}
	if filepath.IsAbs(m.Executable) || m.dir == "" {
		return m.Executable
	}
	if _, err := os.Stat(filepath.Join(m.dir, m.Executable)); err == nil {
		return m.Executable
	}
	suffixed := m.Executable + "-" + goos + "-" + goarch
	if goos == "windows" {
		suffixed += ".exe"
	}
	if _, err := os.Stat(filepath.Join(m.dir, suffixed)); err == nil {
		return suffixed
	}
	return ""
}

// HostExecutableRel resolves the binary for the running host and returns its
// manifest-relative path, or an error naming the platforms the package does
// provide. Used by `mhl extension install` to vendor just the one binary.
func (m *Manifest) HostExecutableRel() (string, error) {
	return m.ExecutableRelFor(runtime.GOOS, runtime.GOARCH)
}

// ExecutableRelFor is HostExecutableRel for another platform — what `mhl
// extension bundle --target` vendors when it prepares a runtime archive built
// for goos/goarch.
func (m *Manifest) ExecutableRelFor(goos, goarch string) (string, error) {
	if rel := m.executableRel(goos, goarch); rel != "" {
		return rel, nil
	}
	target := goos + "/" + goarch
	if got := m.availablePlatforms(); len(got) > 0 {
		return "", fmt.Errorf("no %s binary — this package provides: %s", target, strings.Join(got, ", "))
	}
	return "", fmt.Errorf("no %s binary at %q", target, m.Executable)
}

// availablePlatforms lists the "<goos>/<goarch>" a multi-platform package
// ships, discovered from the "<executable>-*" files next to the manifest.
func (m *Manifest) availablePlatforms() []string {
	if m.Executable == "" || m.dir == "" {
		return nil
	}
	matches, _ := filepath.Glob(filepath.Join(m.dir, m.Executable+"-*"))
	var out []string
	for _, p := range matches {
		tail := strings.TrimPrefix(filepath.Base(p), filepath.Base(m.Executable)+"-")
		tail = strings.TrimSuffix(tail, ".exe")
		if i := strings.LastIndex(tail, "-"); i > 0 {
			out = append(out, tail[:i]+"/"+tail[i+1:])
		}
	}
	sort.Strings(out)
	return out
}

// AllowsSecret reports whether the manifest permits resolving ref. An empty
// Secrets list means no secret access; "*" means any.
func (m *Manifest) AllowsSecret(ref string) bool {
	for _, allowed := range m.Perms.Secrets {
		if allowed == "*" || allowed == ref {
			return true
		}
	}
	return false
}
