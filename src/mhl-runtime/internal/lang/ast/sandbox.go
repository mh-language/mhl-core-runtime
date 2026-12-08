package ast

import (
	"fmt"
	"sort"
	"strings"
)

// SandboxKeys are the fields a `sandbox:` object may carry — an agent's
// property and cmd.exec/cmd.exec_all's named argument alike. The interpreter
// (ReadSandbox) and lint (SandboxFieldProblem, over a literal) both read
// through this file, so they refuse the same things with the same words.
var SandboxKeys = []string{"image", "network", "read_only", "credentials"}

// SandboxConfig is a `sandbox:` value read: the container a process runs in.
type SandboxConfig struct {
	// Image is the container image, e.g. "node:22".
	Image string
	// Network gives the container a network; false runs it with none.
	Network bool
	// ReadOnly mounts the working directory read-only.
	ReadOnly bool
	// Credentials are paths under the caller's home, each written "~/...",
	// mounted read-write at the same place under the container's home: a
	// CLI's login (`~/.codex`) the process then reads and refreshes.
	Credentials []string
}

// SandboxShape is how an error names the expected value.
const SandboxShape = "an object {image, network?, read_only?, credentials?}"

// ReadSandbox reads an evaluated `sandbox:` value: null is no sandbox (nil),
// an object is read field by field (SandboxFieldProblem), and `image` is
// required. Anything else is an error, never ignored.
func ReadSandbox(v any) (*SandboxConfig, error) {
	if v == nil {
		return nil, nil
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("sandbox must be %s, got %s", SandboxShape, sandboxTypeName(v))
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var cfg SandboxConfig
	for _, k := range keys {
		if msg := SandboxFieldProblem(k, obj[k]); msg != "" {
			return nil, fmt.Errorf("%s", msg)
		}
		switch k {
		case "image":
			cfg.Image = obj[k].(string)
		case "network":
			cfg.Network, _ = obj[k].(bool)
		case "read_only":
			cfg.ReadOnly, _ = obj[k].(bool)
		case "credentials":
			items, _ := obj[k].([]any)
			for _, item := range items {
				cfg.Credentials = append(cfg.Credentials, item.(string))
			}
		}
	}
	if cfg.Image == "" {
		return nil, fmt.Errorf("%s", SandboxMissingImage)
	}
	return &cfg, nil
}

// SandboxMissingImage is the error for a `sandbox:` object without `image`.
const SandboxMissingImage = `sandbox needs an image, e.g. sandbox: { image: "node:22" }`

// SandboxFieldProblem reports what is wrong with one field of a `sandbox:`
// object — an unknown name, an image that is not a non-empty string, a
// network or read_only that is not a bool (null leaves the default), a
// credentials that is not an array of "~/..." paths (SandboxCredentialProblem)
// — or "" when it is fine.
func SandboxFieldProblem(key string, v any) string {
	switch key {
	case "image":
		s, ok := v.(string)
		if !ok {
			return "sandbox: image must be a string, got " + sandboxTypeName(v)
		}
		if strings.TrimSpace(s) == "" {
			return "sandbox: image is empty"
		}
	case "network", "read_only":
		if _, ok := v.(bool); !ok && v != nil {
			return fmt.Sprintf("sandbox: %s must be a bool, got %s", key, sandboxTypeName(v))
		}
	case "credentials":
		if v == nil {
			return ""
		}
		items, ok := v.([]any)
		if !ok {
			return "sandbox: credentials must be an array of paths under your home, e.g. [\"~/.codex\"], got " + sandboxTypeName(v)
		}
		for i, item := range items {
			p, ok := item.(string)
			if !ok {
				return fmt.Sprintf("sandbox: credentials[%d] must be a string, got %s", i, sandboxTypeName(item))
			}
			if msg := SandboxCredentialProblem(p); msg != "" {
				return fmt.Sprintf("sandbox: credentials[%d]: %s", i, msg)
			}
		}
	default:
		return fmt.Sprintf("sandbox: unknown field %q — a sandbox reads only %s", key, strings.Join(SandboxKeys, ", "))
	}
	return ""
}

// SandboxCredentialProblem reports what is wrong with one `credentials:`
// path, or "": it must be "~/" and a path under the home, never the home
// itself, with no "." or ".." segment — a sandbox mounts one CLI's login,
// not the whole home or a path outside it.
func SandboxCredentialProblem(p string) string {
	rest, ok := strings.CutPrefix(p, "~/")
	if !ok {
		return fmt.Sprintf("%q must start with ~/ (a path under your home)", p)
	}
	rest = strings.TrimRight(rest, "/")
	if rest == "" {
		return fmt.Sprintf("%q is your whole home: name the CLI's own directory or file, e.g. \"~/.codex\"", p)
	}
	for _, seg := range strings.Split(rest, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Sprintf("%q must be a plain path under your home, without empty, . or .. segments", p)
		}
	}
	return ""
}

// SandboxExprProblems reports what ReadSandbox would refuse in a `sandbox:`
// expression, as far as its literal parts show: a literal that is not an
// object, an unknown field, a literal field of the wrong type, a missing
// image. What only the run knows (`image: Images.pick()`) reports nothing.
func SandboxExprProblems(e *Expr) []string {
	if obj := BareObject(e); obj != nil {
		var out []string
		image := false
		for _, f := range obj.Fields {
			key, ok := objectFieldKey(f)
			if !ok || f.Value == nil {
				continue
			}
			if key == "image" {
				image = true
			}
			v, literal := LiteralValue(f.Value)
			if !literal {
				v = sandboxUnknown{}
			}
			if msg := SandboxFieldProblem(key, v); msg != "" && (literal || !isSandboxKey(key)) {
				out = append(out, msg)
			}
		}
		if !image {
			out = append(out, SandboxMissingImage)
		}
		return out
	}
	v, literal := LiteralValue(e)
	if !literal || v == nil {
		return nil
	}
	return []string{"sandbox must be " + SandboxShape + ", got " + sandboxTypeName(v)}
}

// sandboxUnknown stands for a field value only the run knows.
type sandboxUnknown struct{}

func isSandboxKey(key string) bool {
	for _, k := range SandboxKeys {
		if k == key {
			return true
		}
	}
	return false
}

// sandboxTypeName names a value's mhl type for an error message.
func sandboxTypeName(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case bool:
		return "bool"
	case float64, int, int64:
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return fmt.Sprintf("%T", v)
}
