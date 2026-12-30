package cli

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/a2aserver"
	"github.com/mh-language/mhl-core-runtime/internal/execsvc"
	"github.com/mh-language/mhl-core-runtime/internal/mcpserver"
	"github.com/mh-language/mhl-core-runtime/internal/pack"
)

// workflowsKeyEnv carries the workflows pack's AES-256 key, 64 hex
// characters. Never a flag: argv is readable by every process on the host.
const workflowsKeyEnv = "MHL_SERVE_WORKFLOWS_KEY"

// runServe implements:
//
//	mhl serve mcp [dir]
//	mhl serve mcp --http [--addr host:port] [--token t] [--state-dir path] [--single-replica] [--workflows-pack file] [dir]
//	mhl serve a2a [--addr host:port] [--token t] [--principal-header h] [--public-url u] [--drain-timeout d] [dir]
//
// All expose every pipeline/workflow declared under dir (default ".") to
// another agent: `mcp` as MCP tools over newline-delimited JSON-RPC on
// stdin/stdout (the form an MCP client uses when it spawns this process) or,
// with --http, over the Streamable HTTP transport (one JSON-RPC message per
// POST /mcp); `a2a` as Agent2Agent skills over HTTP JSON-RPC. Diagnostics go
// to stderr; for stdio `mcp`, stdout is a raw protocol stream.
//
// With --workflows-pack (MHL_SERVE_WORKFLOWS_PACK) and the key in
// MHL_SERVE_WORKFLOWS_KEY, `mcp --http` loads its program and prompts from
// that encrypted pack, decrypted only in memory; dir is then only the root
// paths handed to subprocesses are composed under (the host materializes
// those files there).
func runServe(args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: mhl serve <mcp|a2a> [args]")
	}
	switch args[0] {
	case "mcp":
		return runServeMCP(args[1:], out)
	case "a2a":
		return runServeA2A(args[1:], out)
	default:
		return fmt.Errorf("unknown serve target %q (want: mcp, a2a)", args[0])
	}
}

func runServeMCP(args []string, out io.Writer) error {
	// Taken out of the environment before anything else runs: every
	// subprocess this process spawns (agent CLIs, cmd.exec) inherits it,
	// and a workflow could read it back with env().
	packKey, packKeySet := os.LookupEnv(workflowsKeyEnv)
	os.Unsetenv(workflowsKeyEnv)
	packPath := os.Getenv("MHL_SERVE_WORKFLOWS_PACK")

	var (
		httpMode   bool
		addr       = "127.0.0.1:8711"
		token      = os.Getenv("MHL_SERVE_TOKEN")
		stateDir   = os.Getenv("MHL_SERVE_STATE_DIR")
		principalH = os.Getenv("MHL_SERVE_PRINCIPAL_HEADER")
		dir        string
	)
	singleRepl := false
	if v := os.Getenv("MHL_SERVE_SINGLE_REPLICA"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("MHL_SERVE_SINGLE_REPLICA %q: want a boolean", v)
		}
		singleRepl = b
	}
	var drainTimeout time.Duration
	if v := os.Getenv("MHL_SERVE_DRAIN_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("MHL_SERVE_DRAIN_TIMEOUT %q: %w", v, err)
		}
		drainTimeout = d
	}
	var maxRuns int
	if v := os.Getenv("MHL_SERVE_MAX_CONCURRENT_RUNS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("MHL_SERVE_MAX_CONCURRENT_RUNS %q: want a non-negative integer", v)
		}
		maxRuns = n
	}
	var runLockTTL, sessionTTL, terminalRunTTL time.Duration
	if v := os.Getenv("MHL_SERVE_RUN_LOCK_TTL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("MHL_SERVE_RUN_LOCK_TTL %q: %w", v, err)
		}
		runLockTTL = d
	}
	if v := os.Getenv("MHL_SERVE_SESSION_TTL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("MHL_SERVE_SESSION_TTL %q: %w", v, err)
		}
		sessionTTL = d
	}
	if v := os.Getenv("MHL_SERVE_TERMINAL_RUN_TTL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("MHL_SERVE_TERMINAL_RUN_TTL %q: %w", v, err)
		}
		terminalRunTTL = d
	}
	var err error
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--http":
			httpMode = true
		case "--addr":
			if i+1 >= len(args) {
				return fmt.Errorf("--addr requires a host:port argument")
			}
			i++
			addr = args[i]
		case "--token":
			if i+1 >= len(args) {
				return fmt.Errorf("--token requires an argument")
			}
			i++
			token = args[i]
		case "--state-dir":
			if i+1 >= len(args) {
				return fmt.Errorf("--state-dir requires a path argument")
			}
			i++
			stateDir = args[i]
		case "--drain-timeout":
			if i+1 >= len(args) {
				return fmt.Errorf("--drain-timeout requires a duration argument (e.g. 30s)")
			}
			i++
			drainTimeout, err = time.ParseDuration(args[i])
			if err != nil {
				return fmt.Errorf("--drain-timeout %q: %w", args[i], err)
			}
		case "--max-concurrent-runs":
			if i+1 >= len(args) {
				return fmt.Errorf("--max-concurrent-runs requires an integer argument")
			}
			i++
			maxRuns, err = strconv.Atoi(args[i])
			if err != nil || maxRuns < 0 {
				return fmt.Errorf("--max-concurrent-runs %q: want a non-negative integer", args[i])
			}
		case "--principal-header":
			if i+1 >= len(args) {
				return fmt.Errorf("--principal-header requires a header name (e.g. X-Mhl-Principal)")
			}
			i++
			principalH = args[i]
		case "--single-replica":
			singleRepl = true
		case "--workflows-pack":
			if i+1 >= len(args) {
				return fmt.Errorf("--workflows-pack requires a file argument")
			}
			i++
			packPath = args[i]
		default:
			if dir != "" {
				return fmt.Errorf("unexpected argument %q", args[i])
			}
			dir = args[i]
		}
	}
	if dir == "" {
		dir = "."
	}

	var packFS *pack.FS
	switch {
	case packPath != "":
		if !httpMode {
			return fmt.Errorf("--workflows-pack requires --http")
		}
		if !packKeySet || strings.TrimSpace(packKey) == "" {
			return fmt.Errorf("--workflows-pack needs its key in %s", workflowsKeyEnv)
		}
		if packFS, err = openWorkflowsPack(packPath, packKey); err != nil {
			return err
		}
	case strings.TrimSpace(packKey) != "":
		return fmt.Errorf("%s is set but no --workflows-pack / MHL_SERVE_WORKFLOWS_PACK was given", workflowsKeyEnv)
	}

	// SIGINT/SIGTERM cancel the server context so an in-flight run stops and
	// the server returns cleanly.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	defer startTelemetry(os.Stderr)()
	defer loadSessionExtensions(os.Stderr)()

	if httpMode {
		if principalH != "" && token == "" {
			return fmt.Errorf("--principal-header needs --token / MHL_SERVE_TOKEN: without the shared gateway↔mhl secret the header is client-spoofable")
		}
		if token == "" && !isLoopbackAddr(addr) {
			fmt.Fprintf(os.Stderr, "mhl serve mcp --http: warning: binding %s with no --token/MHL_SERVE_TOKEN — the endpoint is unauthenticated\n", addr)
		}

		// An `extension state <Name>` (legacy: `extension store`) declaration
		// in the workflow directory
		// backs durable state (sessions + checkpoints) with that extension;
		// otherwise the on-disk .mhl/state tree is used.
		// The directory is parsed once here, for that scan, and the same
		// ASTs are what ServeHTTP loads the workflows from.
		var files []execsvc.File
		var source string
		if packFS != nil {
			files, err = execsvc.ParseFS(dir, packFS)
			source = packPath
		} else {
			files, err = execsvc.ParseDir(dir)
		}
		if err != nil {
			return err
		}
		store, closeStore, err := discoverStoreExtension(dir, files, os.Stderr)
		if err != nil {
			return err
		}
		defer closeStore()
		if store == nil && stateDir == "" {
			fmt.Fprintf(os.Stderr, "mhl serve mcp --http: note: no --state-dir/MHL_SERVE_STATE_DIR and no `extension state` — async run state is per-process and lost on restart\n")
		}

		cfg := mcpserver.HTTPConfig{
			Addr:              addr,
			Dir:               dir,
			Token:             token,
			StateDir:          stateDir,
			PrincipalHeader:   principalH,
			Store:             store,
			Files:             files,
			Source:            source,
			DrainTimeout:      drainTimeout,
			MaxConcurrentRuns: maxRuns,
			SingleReplica:     singleRepl,
			RunLockTTL:        runLockTTL,
			SessionTTL:        sessionTTL,
			TerminalRunTTL:    terminalRunTTL,
		}
		if packFS != nil {
			// Only when set: a nil *pack.FS in the interface would read as a
			// configured FS.
			cfg.FS = packFS
		}
		return mcpserver.ServeHTTP(ctx, cfg, os.Stderr)
	}
	return mcpserver.Serve(ctx, dir, os.Stdin, os.Stdout, os.Stderr)
}

// openWorkflowsPack decrypts the pack at path with the hex key keyHex into an
// in-memory FS. The decoded key is zeroed once the pack is open; any failure —
// a malformed key, a wrong key, one tampered byte — is fatal, nothing served.
func openWorkflowsPack(path, keyHex string) (*pack.FS, error) {
	key, err := hex.DecodeString(strings.TrimSpace(keyHex))
	defer clear(key)
	if err != nil || len(key) != pack.KeySize {
		return nil, fmt.Errorf("%s: want %d hex characters", workflowsKeyEnv, 2*pack.KeySize)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("--workflows-pack: %w", err)
	}
	files, err := pack.Open(raw, key)
	if err != nil {
		return nil, fmt.Errorf("--workflows-pack %s: %w", path, err)
	}
	return pack.NewFS(files)
}

// isLoopbackAddr reports whether a host:port binds only the loopback
// interface.
func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func runServeA2A(args []string, out io.Writer) error {
	addr := "127.0.0.1:8710"
	token := os.Getenv("MHL_SERVE_TOKEN")
	principalH := os.Getenv("MHL_SERVE_PRINCIPAL_HEADER")
	publicURL := os.Getenv("MHL_SERVE_PUBLIC_URL")
	var drainTimeout time.Duration
	if v := os.Getenv("MHL_SERVE_DRAIN_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("MHL_SERVE_DRAIN_TIMEOUT %q: %w", v, err)
		}
		drainTimeout = d
	}
	var dir string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--addr":
			if i+1 >= len(args) {
				return fmt.Errorf("--addr requires a host:port argument")
			}
			i++
			addr = args[i]
		case "--token":
			if i+1 >= len(args) {
				return fmt.Errorf("--token requires an argument")
			}
			i++
			token = args[i]
		case "--principal-header":
			if i+1 >= len(args) {
				return fmt.Errorf("--principal-header requires a header name (e.g. X-Mhl-Principal)")
			}
			i++
			principalH = args[i]
		case "--public-url":
			if i+1 >= len(args) {
				return fmt.Errorf("--public-url requires a URL argument")
			}
			i++
			publicURL = args[i]
		case "--drain-timeout":
			if i+1 >= len(args) {
				return fmt.Errorf("--drain-timeout requires a duration argument (e.g. 30s)")
			}
			i++
			d, err := time.ParseDuration(args[i])
			if err != nil {
				return fmt.Errorf("--drain-timeout %q: %w", args[i], err)
			}
			drainTimeout = d
		default:
			if dir != "" {
				return fmt.Errorf("unexpected argument %q", args[i])
			}
			dir = args[i]
		}
	}
	if dir == "" {
		dir = "."
	}
	if principalH != "" && token == "" {
		return fmt.Errorf("--principal-header needs --token / MHL_SERVE_TOKEN: without the shared gateway↔mhl secret the header is client-spoofable")
	}
	if token == "" && !isLoopbackAddr(addr) {
		fmt.Fprintf(os.Stderr, "mhl serve a2a: warning: binding %s with no --token/MHL_SERVE_TOKEN — the endpoint is unauthenticated\n", addr)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	defer startTelemetry(os.Stderr)()
	defer loadSessionExtensions(out)()

	return a2aserver.ServeConfig(ctx, addr, dir, a2aserver.Config{
		Token:           token,
		PrincipalHeader: principalH,
		PublicURL:       publicURL,
		DrainTimeout:    drainTimeout,
	}, out)
}
