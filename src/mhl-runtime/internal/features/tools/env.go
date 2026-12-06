package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// Env describes a subprocess's environment relative to mhl's own — the
// `env:`, `env_remove:` and `env_clear:` of cmd.exec, cmd.exec_all and a
// cli/* agent. It is applied in a fixed order whatever order the program
// wrote it in: Clear first, then Remove, then Set. The zero Env inherits
// mhl's environment unchanged, as a command did before these existed.
//
// Names compare case-insensitively on Windows, as Windows itself does, so
// `env_remove: ["Path"]` drops `PATH` there; elsewhere they are exact.
type Env struct {
	// Clear starts the child from an empty environment instead of mhl's.
	// On Windows the child still gets SYSTEMROOT (os/exec adds it: almost
	// nothing starts without it); nothing else is added on any platform.
	Clear bool
	// Remove names variables dropped from the inherited environment.
	Remove []string
	// Set adds or overrides variables.
	Set map[string]string
}

// IsZero reports whether e leaves the inherited environment unchanged.
func (e Env) IsZero() bool {
	return !e.Clear && len(e.Remove) == 0 && len(e.Set) == 0
}

// Validate refuses a name a process environment cannot carry ("", one with
// "=" or NUL) and a NUL in a value, and a name both removed and set, which
// would leave the reader guessing which one wins. Errors name the variable,
// never its value.
func (e Env) Validate() error {
	fold := runtime.GOOS == "windows"
	removed := make(map[string]bool, len(e.Remove))
	for _, name := range e.Remove {
		if err := checkEnvName(name); err != nil {
			return fmt.Errorf("env_remove: %w", err)
		}
		removed[envKey(name, fold)] = true
	}
	for _, name := range e.SetNames() {
		if err := checkEnvName(name); err != nil {
			return fmt.Errorf("env: %w", err)
		}
		if strings.ContainsRune(e.Set[name], 0) {
			return fmt.Errorf("env: the value of %q contains a NUL byte", name)
		}
		if removed[envKey(name, fold)] {
			return fmt.Errorf("env: %q is both set in env and listed in env_remove", name)
		}
	}
	return nil
}

func checkEnvName(name string) error {
	switch {
	case name == "":
		return fmt.Errorf("a variable name is empty")
	case strings.ContainsAny(name, "=\x00"):
		return fmt.Errorf("variable name %q contains \"=\" or a NUL byte", name)
	}
	return nil
}

// SetNames returns the names in Set, sorted — a deterministic order for the
// child's environment and for a cache key.
func (e Env) SetNames() []string {
	names := make([]string, 0, len(e.Set))
	for name := range e.Set {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Environ returns the child's environment for a command started in dir, in
// exec.Cmd.Env form, or nil when e is zero (exec.Cmd then inherits mhl's
// environment exactly as before).
func (e Env) Environ(dir string) []string {
	if e.IsZero() {
		return nil
	}
	return e.environ(os.Environ(), dir, runtime.GOOS)
}

// environ is Environ over an explicit base environment and GOOS, so the
// Windows name folding is testable on every platform.
func (e Env) environ(base []string, dir, goos string) []string {
	fold := goos == "windows"
	out := []string{}
	if !e.Clear {
		drop := make(map[string]bool, len(e.Remove)+len(e.Set))
		for _, name := range e.Remove {
			drop[envKey(name, fold)] = true
		}
		for name := range e.Set {
			drop[envKey(name, fold)] = true
		}
		for _, kv := range base {
			name, _, _ := strings.Cut(kv, "=")
			if !drop[envKey(name, fold)] {
				out = append(out, kv)
			}
		}
		// os/exec sets PWD to Dir only when it builds the environment
		// itself (Env nil); keep that for an inherited one.
		if dir != "" && goos != "windows" && goos != "plan9" {
			if _, set := e.Set["PWD"]; !set {
				out = withPWD(out, dir)
			}
		}
	}
	for _, name := range e.SetNames() {
		out = append(out, name+"="+e.Set[name])
	}
	return out
}

// withPWD sets PWD to dir, as os/exec does for a command that inherits
// mhl's environment.
func withPWD(env []string, dir string) []string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return env
	}
	for i, kv := range env {
		if strings.HasPrefix(kv, "PWD=") {
			env[i] = "PWD=" + abs
			return env
		}
	}
	return append(env, "PWD="+abs)
}

func envKey(name string, fold bool) string {
	if fold {
		return strings.ToUpper(name)
	}
	return name
}
