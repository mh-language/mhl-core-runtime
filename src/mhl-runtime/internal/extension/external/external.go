package external

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
)

// hostName / hostVersion identify this runtime in the handshake. hostVersion
// is overwritten by the CLI at init, like mcp.ClientVersion.
var (
	hostName    = "mhl"
	hostVersion = "0"
)

// SetHostVersion lets the composition root report the real CLI version in the
// handshake.
func SetHostVersion(v string) { hostVersion = v }

// shutdownGrace bounds how long Close waits for a cooperative exit before it
// kills the child.
const shutdownGrace = 3 * time.Second

// maxRestarts caps how many times a crashed extension is respawned within one
// runtime lifetime, so a boot-looping extension fails the run instead of
// forking forever.
const maxRestarts = 3

// External adapts a persistent child process to extension.Extension. One
// process is shared by every declaration of the kinds this extension serves;
// it is started on first call, not at registration.
type External struct {
	manifest *Manifest
	origin   extension.Origin

	mu          sync.Mutex
	host        extension.HostContext
	proc        *process
	restarts    int
	warnedPerms bool     // OS-perms-not-enforced notice emitted once
	caps        []string // optional capabilities from the last handshake
	capsKnown   bool

	// check compares the extension's files with the hashes its lock entry
	// pins (verifyLocked); nil for one built from a manifest alone.
	check     func() error
	checkOnce sync.Once
	checkErr  error
}

// New builds an External from a loaded manifest. Its origin is
// extension.OriginProject: an extension someone chose to run.
func New(m *Manifest) *External { return newWithOrigin(m, extension.OriginProject) }

func newWithOrigin(m *Manifest, origin extension.Origin) *External {
	return &External{manifest: m, origin: origin}
}

// newLocked builds an External whose files must match entry before its
// process may start. A run may skip the hashes for files a run of this user
// already verified unchanged (verifyLockedCached).
func newLocked(m *Manifest, origin extension.Origin, entry LockEntry) *External {
	e := newWithOrigin(m, origin)
	e.check = func() error { return verifyLockedCached(m, entry, origin) }
	return e
}

// verify runs check the first time and returns its answer from then on.
func (e *External) verify() error {
	e.checkOnce.Do(func() {
		if e.check != nil {
			e.checkErr = e.check()
		}
	})
	return e.checkErr
}

// serves reports whether a declaration u stands for can resolve to e: the
// provider it names, or else any provider of its kind.
func (e *External) serves(u extension.Use) bool {
	if u.Provider != "" {
		return u.Provider == e.manifest.ID
	}
	return slices.ContainsFunc(e.manifest.Declares, func(d extension.DeclarationSpec) bool { return d.Kind == u.Kind })
}

// Origin is where the extension was discovered (extension.Origined): the
// Registry ranks the providers of one kind by it.
func (e *External) Origin() extension.Origin { return e.origin }

func (e *External) ID() string      { return e.manifest.ID }
func (e *External) Version() string { return e.manifest.Version }

// Declarations comes straight from the manifest — lint and the LSP read it
// without the process ever running.
func (e *External) Declarations() []extension.DeclarationSpec {
	return e.manifest.Declares
}

// Validate does the static checks the manifest allows without I/O.
func (e *External) Validate(decl extension.Declaration) []extension.Diagnostic {
	for _, spec := range e.manifest.Declares {
		if spec.Kind != decl.Kind {
			continue
		}
		var diags []extension.Diagnostic
		known := map[string]bool{}
		for _, p := range spec.Properties {
			known[p.Name] = true
		}
		for _, p := range decl.Props {
			if len(known) > 0 && !known[p.Name] {
				diags = append(diags, extension.Diagnostic{
					Severity: extension.SeverityWarning,
					Code:     "unknown-property",
					Pos:      p.Pos,
					Message:  fmt.Sprintf("%s %q has no property %q", decl.Kind, decl.Name, p.Name),
				})
			}
		}
		return diags
	}
	return []extension.Diagnostic{{
		Severity: extension.SeverityError,
		Code:     "unknown-kind",
		Pos:      decl.Pos,
		Message:  fmt.Sprintf("extension %q does not serve kind %q", e.manifest.ID, decl.Kind),
	}}
}

// Bind captures the host; the process starts on the first Call.
func (e *External) Bind(decl extension.Declaration, host extension.HostContext) (extension.Instance, error) {
	e.mu.Lock()
	e.host = host
	e.mu.Unlock()
	return &externalInstance{ext: e, decl: decl}, nil
}

// Close shuts the child down gracefully, then kills it if it overstays.
func (e *External) Close() error {
	e.mu.Lock()
	p := e.proc
	e.proc = nil
	e.mu.Unlock()
	if p == nil {
		return nil
	}
	p.close(shutdownGrace)
	if !p.isClosed() {
		p.kill()
	}
	return nil
}

// process returns a live child, starting or restarting it as needed.
func (e *External) process(ctx context.Context) (*process, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.proc != nil && !e.proc.isClosed() {
		return e.proc, nil
	}
	if e.proc != nil {
		// The previous child died. Respawn, up to the cap.
		if e.restarts >= maxRestarts {
			return nil, fmt.Errorf("extension %q keeps exiting (restarted %d times): %w", e.manifest.ID, e.restarts, e.proc.exitOrGone())
		}
		e.restarts++
	}

	if _, rerr := e.manifest.HostExecutableRel(); rerr != nil {
		return nil, fmt.Errorf("starting extension %q: %w", e.manifest.ID, rerr)
	}
	// Normally long done (Set.Load), but nothing starts without it.
	if err := e.verify(); err != nil {
		return nil, fmt.Errorf("starting extension %q: %w", e.manifest.ID, err)
	}
	e.warnUnenforcedPerms()
	p, err := startProcess(e.manifest.ExecutablePath(), e.manifest.Args, e.childEnv(), &hostBridge{
		host:     e.host,
		manifest: e.manifest,
	})
	if err != nil {
		return nil, fmt.Errorf("starting extension %q: %w", e.manifest.ID, err)
	}
	res, err := handshake(ctx, p)
	if err != nil {
		p.kill()
		return nil, fmt.Errorf("extension %q handshake: %w", e.manifest.ID, err)
	}
	e.caps, e.capsKnown = res.Capabilities, true
	p.cancelable.Store(slices.Contains(res.Capabilities, CapabilityCancel))
	e.proc = p
	return p, nil
}

// Capabilities returns the optional capabilities the extension advertised in
// its initialize handshake (e.g. "cas" for a `store` extension that supports
// atomic compare-and-swap). It starts the child process if it is not already
// running. An extension that advertises none returns an empty slice.
func (e *External) Capabilities(ctx context.Context) ([]string, error) {
	e.mu.Lock()
	known, caps := e.capsKnown, e.caps
	e.mu.Unlock()
	if known {
		return caps, nil
	}
	if _, err := e.process(ctx); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.caps, nil
}

// childEnv is the environment the extension process runs with: minimal on
// purpose — no ambient secrets; the extension asks for credentials through
// secret.resolve, and inherits only the host variables its manifest's
// permissions.environment names (Manifest.launchEnv).
func (e *External) childEnv() []string { return e.manifest.launchEnv() }

// warnUnenforcedPerms emits a one-time notice (via the host log) when a
// manifest declares OS-level permissions — `network`, `filesystem`, or
// `subprocess` — that the host does NOT enforce today. The extension runs as
// an ordinary child process with the host's own privileges; those fields are
// advisory, for an external policy layer or a future OS sandbox. `secrets`
// IS enforced (Manifest.AllowsSecret), so it is deliberately not named here.
// A bundled extension is exempt: it ships inside the runtime's release, pinned
// by hash, with the trust of the binary itself — like the built-in it
// replaces, which never warned. The caller holds e.mu.
func (e *External) warnUnenforcedPerms() {
	if e.warnedPerms || e.host == nil || e.origin == extension.OriginBundled {
		return
	}
	p := e.manifest.Perms
	if len(p.Network) == 0 && len(p.Filesystem) == 0 && !p.Subprocess {
		return
	}
	e.warnedPerms = true
	e.host.Logf("extension %q: manifest declares OS-level permissions (network/filesystem/subprocess) "+
		"that the mhl host does not enforce — the extension runs with this process's privileges; "+
		"isolate untrusted extensions with a container or an unprivileged user", e.manifest.ID)
}

func handshake(ctx context.Context, p *process) (initializeResult, error) {
	raw, err := p.call(ctx, "initialize", initializeParams{
		APIVersion:  APIVersion,
		Host:        hostName,
		HostVersion: hostVersion,
	})
	if err != nil {
		return initializeResult{}, err
	}
	var res initializeResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return initializeResult{}, fmt.Errorf("malformed initialize result: %w", err)
	}
	if res.APIVersion != APIVersion {
		return res, fmt.Errorf("extension speaks API %q, host speaks %q", res.APIVersion, APIVersion)
	}
	return res, nil
}

// externalInstance is one bound declaration. Every instance of one External
// shares that External's single child process.
type externalInstance struct {
	ext  *External
	decl extension.Declaration
}

func (i *externalInstance) Methods() []extension.MethodSpec {
	for _, spec := range i.ext.manifest.Declares {
		if spec.Kind == i.decl.Kind {
			return spec.Methods
		}
	}
	return nil
}

func (i *externalInstance) Call(ctx context.Context, req extension.CallRequest) (extension.Value, error) {
	p, err := i.ext.process(ctx)
	if err != nil {
		return nil, err
	}

	raw, err := p.call(ctx, "call", callParams{
		Declaration: mustRaw(req.Declaration),
		Operation:   req.Method,
		Args:        rawSlice(req.Args),
		NamedArgs:   rawMap(req.NamedArgs),
	})
	if err != nil {
		// Redact anything the extension emitted that reaches this error —
		// its message and any captured stderr — so a credential it resolved
		// through secret.resolve cannot leak back out through a failure.
		redact := i.ext.redactor()
		if tail := p.stderrText(); tail != "" && p.isClosed() {
			return nil, fmt.Errorf("%s.%s: %s\n--- extension stderr ---\n%s",
				i.decl.Name, req.Method, redact(err.Error()), redact(tail))
		}
		return nil, fmt.Errorf("%s.%s: %s", i.decl.Name, req.Method, redact(err.Error()))
	}
	if len(raw) == 0 {
		return nil, nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("%s.%s: decoding result: %w", i.decl.Name, req.Method, err)
	}
	return v, nil
}

// hostBridge adapts extension.HostContext to the process's inboundHandler,
// enforcing the manifest's secret allow-list.
type hostBridge struct {
	host     extension.HostContext
	manifest *Manifest
}

func (b *hostBridge) resolveSecret(ref string) (string, error) {
	if !b.manifest.AllowsSecret(ref) {
		return "", fmt.Errorf("manifest does not permit resolving %s", ref)
	}
	if b.host == nil {
		return "", fmt.Errorf("no host secret resolver available")
	}
	return b.host.ResolveSecret(ref)
}

func (b *hostBridge) logLine(msg string) {
	if b.host != nil {
		b.host.Logf("%s", msg)
	}
}

// alive reports whether the child process is currently up. Used by Smoke to
// tell "the extension answered with an error" (still alive, protocol-ok) from
// "the extension crashed or the pipe broke" (dead, a real failure).
func (e *External) alive() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.proc != nil && !e.proc.isClosed()
}

// redactor returns a function that masks known secrets in a string, via the
// bound host. It falls back to identity when no host is set (tests, metadata
// paths).
func (e *External) redactor() func(string) string {
	e.mu.Lock()
	host := e.host
	e.mu.Unlock()
	if host == nil {
		return func(s string) string { return s }
	}
	return host.Redact
}

func rawSlice(vs []extension.Value) []json.RawMessage {
	if len(vs) == 0 {
		return nil
	}
	out := make([]json.RawMessage, len(vs))
	for i, v := range vs {
		out[i] = mustRaw(v)
	}
	return out
}

func rawMap(m map[string]extension.Value) map[string]json.RawMessage {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]json.RawMessage, len(m))
	for k, v := range m {
		out[k] = mustRaw(v)
	}
	return out
}
