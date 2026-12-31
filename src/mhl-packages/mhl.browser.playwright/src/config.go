package main

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
)

const (
	defaultTimeout     = 60 * time.Second
	defaultIdleTimeout = 15 * time.Minute
)

// defaultServer pins the release this package is tested with: its tools and
// the text of its replies change between releases.
var defaultServer = []string{"npx", "-y", "@playwright/mcp@0.0.88"}

// config is one `extension browser Name from "mhl.browser.playwright" { ... }`
// declaration, read for each call.
type config struct {
	Name        string
	Session     string
	Headless    bool
	Browser     string
	Allowed     hostList
	Server      []string
	Timeout     time.Duration
	IdleTimeout time.Duration

	Upstream     upstream
	StorageState string // the saved login's file; "" is none
	LoginPages   []loginPage
}

// key identifies the browser a call uses: everything that decides how it was
// started, so that a call never reaches one started under other rules. The two
// timeouts belong to the call and are left out.
func (c config) key() string {
	b, _ := json.Marshal([]any{c.Name, c.Session, c.Headless, c.Browser, c.Allowed, c.Server,
		c.Upstream.key(), c.StorageState, c.LoginPages})
	return string(b)
}

func readConfig(d declaration) (config, error) {
	cfg := config{
		Name: d.Name, Session: "default", Headless: true, Browser: "chrome",
		Server: defaultServer, Timeout: defaultTimeout, IdleTimeout: defaultIdleTimeout,
	}
	var proxy string
	var noProxy hostList
	for _, p := range d.Props {
		var err error
		switch p.Name {
		case "allowed_hosts":
			cfg.Allowed, err = hostsProp(p)
		case "session":
			err = decode(p.Name, p.Value, &cfg.Session, "a string")
			if err == nil && strings.TrimSpace(cfg.Session) == "" {
				// An empty value is a missing id: falling back to the default
				// would share a browser its author meant to keep apart.
				err = fmt.Errorf("session must not be empty")
			}
		case "headless":
			err = decode(p.Name, p.Value, &cfg.Headless, "true or false")
		case "browser":
			err = decode(p.Name, p.Value, &cfg.Browser, "a string")
			if err == nil && cfg.Browser != "chrome" && cfg.Browser != "msedge" {
				err = fmt.Errorf(`browser must be "chrome" or "msedge", not %q`, cfg.Browser)
			}
		case "timeout":
			err = durationProp(p, &cfg.Timeout)
		case "idle_timeout":
			err = durationProp(p, &cfg.IdleTimeout)
		case "proxy":
			if string(p.Value) != "null" {
				err = decode(p.Name, p.Value, &proxy, "a string")
			}
		case "no_proxy":
			noProxy, err = hostsProp(p)
		case "storage_state":
			err = decode(p.Name, p.Value, &cfg.StorageState, "a string")
			if err == nil && strings.TrimSpace(cfg.StorageState) == "" {
				err = fmt.Errorf("storage_state must not be empty")
			}
		case "login_pages":
			cfg.LoginPages, err = loginPagesProp(p)
		case "server":
			cfg.Server = nil // or decoding would write into defaultServer's array
			err = decode(p.Name, p.Value, &cfg.Server, "a list of strings")
			if err == nil && (len(cfg.Server) == 0 || cfg.Server[0] == "") {
				err = fmt.Errorf("server must name a command")
			}
		default:
			err = fmt.Errorf("unknown property %q", p.Name)
		}
		if err != nil {
			return config{}, fmt.Errorf("%s: %w", d.Name, err)
		}
	}
	if len(cfg.Allowed) == 0 {
		return config{}, fmt.Errorf(`%s: allowed_hosts is required: the hosts the browser may reach, e.g. ["example.com", "*.example.com"], or ["*"] for any`, d.Name)
	}
	var err error
	if cfg.Upstream, err = readUpstream(proxy, noProxy); err != nil {
		return config{}, fmt.Errorf("%s: %w", d.Name, err)
	}
	return cfg, nil
}

// decode reads a JSON value into dst; null is an error, not a zero value.
func decode(name string, raw json.RawMessage, dst any, want string) error {
	if string(raw) == "null" || json.Unmarshal(raw, dst) != nil {
		return fmt.Errorf("%s must be %s", name, want)
	}
	return nil
}

// durationProp reads a duration literal, which arrives as nanoseconds, or a
// string ("60s"). 0, null and a blank string keep the default.
func durationProp(p property, dst *time.Duration) error {
	return durationOf(p.Name, p.Value, dst)
}

func durationOf(name string, raw json.RawMessage, dst *time.Duration) error {
	var v any
	_ = json.Unmarshal(raw, &v)
	var d time.Duration
	switch t := v.(type) {
	case nil:
		return nil
	case float64:
		if t < 0 || t >= math.MaxInt64 {
			return fmt.Errorf("%s must be a positive duration", name)
		}
		d = time.Duration(t)
	case string:
		if strings.TrimSpace(t) == "" {
			return nil
		}
		var err error
		if d, err = time.ParseDuration(strings.TrimSpace(t)); err != nil || d < 0 {
			return fmt.Errorf("%s: %q is not a duration (write 60s, or a string such as \"60s\")", name, t)
		}
	default:
		return fmt.Errorf("%s must be a duration", name)
	}
	if d > 0 {
		*dst = d
	}
	return nil
}

// hostList is allowed_hosts, lower-cased.
type hostList []string

var hostPattern = regexp.MustCompile(`^(\*|(\*\.)?[a-z0-9_]([a-z0-9_.-]*[a-z0-9])?|[0-9a-f:]*:[0-9a-f:.]*)$`)

func hostsProp(p property) (hostList, error) {
	var list []string
	if err := decode(p.Name, p.Value, &list, "a list of strings"); err != nil {
		return nil, err
	}
	out := make(hostList, 0, len(list))
	for _, s := range list {
		h := strings.ToLower(strings.TrimSpace(s))
		if !hostPattern.MatchString(h) {
			return nil, fmt.Errorf(`%s: %q is not a host: write "example.com", "*.example.com" or "*", without a scheme, port or path`, p.Name, s)
		}
		out = append(out, h)
	}
	return out, nil
}

// allows reports whether host (no port, no brackets) matches the list.
func (l hostList) allows(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" {
		return false
	}
	for _, p := range l {
		if p == "*" || p == host || (strings.HasPrefix(p, "*.") && strings.HasSuffix(host, p[1:]) && len(host) > len(p)-1) {
			return true
		}
	}
	return false
}
