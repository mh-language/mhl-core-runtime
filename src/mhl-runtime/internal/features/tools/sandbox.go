package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Sandbox runs a command in a fresh container instead of on the host: an
// agent's or a cmd.exec's `sandbox: { image, network, read_only }`. The
// command's working directory is the only host path the container sees,
// mounted at SandboxWorkdir; the container starts from an empty environment
// (only Cmd.Env.Set reaches it), with every capability dropped, no
// privilege escalation, the caller's uid:gid where the platform has one,
// and no network unless Network is set. The container is removed when the
// command exits, and forcibly when Cmd.Exec stops it (timeout or cancel):
// killing the runtime's client alone would leave the container running.
type Sandbox struct {
	// Runtime is the container runtime's executable (docker, podman, or a
	// compatible CLI), as FindSandboxRuntime returns it.
	Runtime string
	// Image is the container image the command runs in.
	Image string
	// Network gives the container the runtime's default network; false
	// (the zero value) runs it with none.
	Network bool
	// ReadOnly mounts the working directory read-only.
	ReadOnly bool
	// Credentials are paths relative to the caller's home, slash-separated
	// (".codex", as SandboxCredential returns them), each mounted read-write
	// at the same place under the container's home — a CLI's login, which
	// the command reads and may refresh in place.
	Credentials []string
}

// SandboxWorkdir is where a sandboxed command's working directory is
// mounted, and the directory it starts in.
const SandboxWorkdir = "/work"

// SandboxLabel marks every container a sandbox starts, so one left behind by
// a killed mhl can be found: `docker ps -a --filter label=mhl.sandbox`.
const SandboxLabel = "mhl.sandbox"

// SandboxRuntimeEnv names the variable that picks the container runtime
// (a name on PATH or a path); unset tries docker, then podman.
const SandboxRuntimeEnv = "MHL_SANDBOX_RUNTIME"

// ErrNoSandboxRuntime is returned by FindSandboxRuntime when no container
// runtime is installed.
var ErrNoSandboxRuntime = errors.New("no container runtime found: install Docker or Podman, or set " + SandboxRuntimeEnv)

// SandboxHome is the container's HOME unless the command's env sets one:
// the uid a sandboxed command runs as usually has no home in the image.
const SandboxHome = "/tmp"

// sandboxRemoveTimeout bounds the forced removal of a stopped container.
const sandboxRemoveTimeout = 30 * time.Second

// sandboxIDs returns the uid and gid a sandboxed command runs as (-1 where
// the platform has none). A var so tests can pin it.
var sandboxIDs = func() (int, int) { return os.Getuid(), os.Getgid() }

// FindSandboxRuntime returns the container runtime a sandbox runs with:
// MHL_SANDBOX_RUNTIME when set, else docker, else podman, from PATH.
func FindSandboxRuntime() (string, error) {
	if name := os.Getenv(SandboxRuntimeEnv); name != "" {
		path, err := exec.LookPath(name)
		if err != nil {
			return "", fmt.Errorf("%s=%q: %w", SandboxRuntimeEnv, name, err)
		}
		return path, nil
	}
	for _, name := range []string{"docker", "podman"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", ErrNoSandboxRuntime
}

// containerRun is the runtime invocation that runs name+args in a fresh
// container: the runtime's executable, its arguments, the environment the
// runtime's client itself runs with, and the container's name.
//
// A variable env sets reaches the container by name (`-e NAME`), its value
// carried in the client's environment, so it never appears on a command line
// another local user could read. A name the client reads itself (PATH, HOME,
// TMPDIR, DOCKER_*, ...) is passed with its value instead (`-e NAME=value`),
// so the container's value does not redirect the client. HOME defaults to
// /tmp: the uid the command runs as usually has no home in the image.
func (s *Sandbox) containerRun(dir string, env Env, name string, args []string) (string, []string, Env, string, error) {
	if s.Runtime == "" || s.Image == "" {
		return "", nil, Env{}, "", fmt.Errorf("sandbox: a runtime and an image are required")
	}
	mount := dir
	if mount == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", nil, Env{}, "", fmt.Errorf("sandbox: %w", err)
		}
		mount = wd
	}
	mount, err := filepath.Abs(mount)
	if err != nil {
		return "", nil, Env{}, "", fmt.Errorf("sandbox: %w", err)
	}
	container, err := sandboxName()
	if err != nil {
		return "", nil, Env{}, "", fmt.Errorf("sandbox: %w", err)
	}
	argv := []string{"run", "--rm", "-i", "--init",
		"--name", container, "--label", SandboxLabel + "=1",
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges"}
	if !s.Network {
		argv = append(argv, "--network", "none")
	}
	argv = append(argv, s.userArgs()...)
	volume := mount + ":" + SandboxWorkdir
	if s.ReadOnly {
		volume += ":ro"
	}
	argv = append(argv, "-v", volume, "-w", SandboxWorkdir)
	home := ""
	for _, n := range env.SetNames() {
		if strings.EqualFold(n, "HOME") {
			home = env.Set[n]
		}
	}
	if len(s.Credentials) > 0 {
		hostHome, err := os.UserHomeDir()
		if err != nil {
			return "", nil, Env{}, "", fmt.Errorf("sandbox: credentials: %w", err)
		}
		inside := SandboxHome
		if home != "" {
			inside = strings.TrimRight(home, "/")
		}
		for _, rel := range s.Credentials {
			argv = append(argv, "-v", filepath.Join(hostHome, filepath.FromSlash(rel))+":"+inside+"/"+rel)
		}
	}
	client := Env{}
	for _, n := range env.SetNames() {
		if sandboxClientReads(n) {
			argv = append(argv, "-e", n+"="+env.Set[n])
			continue
		}
		argv = append(argv, "-e", n)
		if client.Set == nil {
			client.Set = map[string]string{}
		}
		client.Set[n] = env.Set[n]
	}
	if home == "" {
		argv = append(argv, "-e", "HOME="+SandboxHome)
	}
	argv = append(argv, s.Image, name)
	argv = append(argv, args...)
	return s.Runtime, argv, client, container, nil
}

// SandboxCredential checks one `credentials:` path — "~/" and a path under
// the caller's home, already held to ast.SandboxCredentialProblem's shape —
// and returns it relative to the home, slash-separated, for
// Sandbox.Credentials. A path that does not exist is an error: the runtime
// would otherwise create an empty, root-owned directory in its place.
func SandboxCredential(p string) (string, error) {
	rel := strings.TrimRight(strings.TrimPrefix(p, "~/"), "/")
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("credentials %q: %w", p, err)
	}
	if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(rel))); err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("credentials %q: not found in your home (%s)", p, home)
		}
		return "", fmt.Errorf("credentials %q: %w", p, err)
	}
	return rel, nil
}

// userArgs makes the command run as the caller's uid:gid, so what it writes
// in the mounted directory belongs to the caller. Podman maps the caller in
// with --userns=keep-id instead (a rootless --user would map to a subuid).
// Windows has no uid: the image's user applies.
func (s *Sandbox) userArgs() []string {
	uid, gid := sandboxIDs()
	if uid < 0 || gid < 0 {
		return nil
	}
	if strings.Contains(strings.ToLower(filepath.Base(s.Runtime)), "podman") {
		return []string{"--userns=keep-id"}
	}
	return []string{"--user", fmt.Sprintf("%d:%d", uid, gid)}
}

// remove force-removes container, ignoring a container already gone. It runs
// under its own deadline: the call's context has already ended.
func (s *Sandbox) remove(container string) {
	ctx, cancel := context.WithTimeout(context.Background(), sandboxRemoveTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, s.Runtime, "rm", "-f", container)
	_ = command.Run()
}

// sandboxClientReads reports whether the runtime's client reads the variable
// name itself, so it must keep the client's own value.
func sandboxClientReads(name string) bool {
	upper := strings.ToUpper(name)
	switch upper {
	case "PATH", "HOME", "TMPDIR", "TMP", "TEMP", "USERPROFILE", "APPDATA", "SYSTEMROOT":
		return true
	}
	for _, prefix := range []string{"DOCKER_", "CONTAINER_", "CONTAINERS_", "PODMAN_", "XDG_"} {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}

// sandboxName is a fresh container name: mhl- and 12 random hex digits.
func sandboxName() (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "mhl-" + hex.EncodeToString(b[:]), nil
}
