package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const defaultTimeout = 30 * time.Second

// The three ways a connection is, or is not, encrypted.
const (
	tlsStartTLS = "starttls"
	tlsImplicit = "implicit"
	tlsNone     = "none"
)

var defaultPorts = map[string]int{tlsStartTLS: 587, tlsImplicit: 465, tlsNone: 25}

// config is one `extension mail Name from "mhl.mail.smtp" { ... }`
// declaration, read for each call.
type config struct {
	Name     string // the declaration's, for error messages
	Host     string
	Port     int
	TLS      string
	Username string
	Password string
	From     *mail.Address // nil: every send names its own
	Allowed  []string      // lower-cased recipient patterns
	Timeout  time.Duration
	Helo     string
}

func readConfig(d declaration) (config, error) {
	cfg := config{Name: d.Name, TLS: tlsStartTLS, Timeout: defaultTimeout}
	allowedGiven := false
	for _, p := range d.Props {
		var err error
		switch p.Name {
		case "host":
			cfg.Host, err = stringProp(p)
			cfg.Host = strings.TrimSpace(cfg.Host)
		case "port":
			cfg.Port, err = portProp(p)
		case "tls":
			cfg.TLS, err = stringProp(p)
			if err == nil && defaultPorts[cfg.TLS] == 0 {
				err = fmt.Errorf(`tls must be one of "starttls", "implicit", "none", not %q`, cfg.TLS)
			}
		case "username":
			cfg.Username, err = stringProp(p)
		case "password":
			cfg.Password, err = stringProp(p)
		case "from":
			var s string
			if s, err = stringProp(p); err == nil && strings.TrimSpace(s) != "" {
				cfg.From, err = parseAddress("from", s)
			}
		case "allowed_recipients":
			allowedGiven = true
			cfg.Allowed, err = patternsProp(p)
		case "timeout":
			var t time.Duration
			if t, err = durationOf("timeout", p.Value); err == nil && t > 0 {
				cfg.Timeout = t
			}
		case "helo":
			cfg.Helo, err = stringProp(p)
			if err == nil && !heloName.MatchString(cfg.Helo) {
				err = fmt.Errorf("helo must be a host name or an address literal, not %q", cfg.Helo)
			}
		default:
			err = fmt.Errorf("unknown property %q", p.Name)
		}
		if err != nil {
			return config{}, fmt.Errorf("%s: %w", d.Name, err)
		}
	}
	switch {
	case cfg.Host == "":
		return config{}, fmt.Errorf(`%s: host is required: host: "smtp.example.com"`, d.Name)
	case strings.ContainsAny(cfg.Host, " \t\r\n/"):
		return config{}, fmt.Errorf("%s: host must be a name or an address, without a scheme or a path", d.Name)
	case !allowedGiven || len(cfg.Allowed) == 0:
		return config{}, fmt.Errorf(`%s: allowed_recipients is required: who this declaration may write to, e.g. ["*@example.com"], or ["*"] for anyone`, d.Name)
	case (cfg.Username == "") != (cfg.Password == ""):
		return config{}, fmt.Errorf("%s: username and password go together: give both, or neither for a relay that takes no login", d.Name)
	}
	if cfg.Port == 0 {
		cfg.Port = defaultPorts[cfg.TLS]
	}
	return cfg, nil
}

// secure reports whether a password may travel on the connection: it is
// encrypted, or it never leaves this machine.
func (c config) secure() bool {
	if c.TLS != tlsNone || strings.EqualFold(c.Host, "localhost") {
		return true
	}
	ip := net.ParseIP(c.Host)
	return ip != nil && ip.IsLoopback()
}

// allows reports whether addr (an addr-spec) matches a recipient pattern.
func (c config) allows(addr string) bool {
	addr = strings.ToLower(addr)
	at := strings.LastIndexByte(addr, '@')
	if at < 0 {
		return false
	}
	domain := addr[at+1:]
	for _, p := range c.Allowed {
		switch {
		case p == "*", p == addr:
			return true
		case strings.HasPrefix(p, "*@*."):
			if strings.HasSuffix(domain, p[3:]) && len(domain) > len(p)-3 {
				return true
			}
		case strings.HasPrefix(p, "*@"):
			if domain == p[2:] {
				return true
			}
		}
	}
	return false
}

var (
	// addrSpec is the addresses this package sends from and to: a dot-atom
	// local part and an ASCII domain. Quoted local parts and internationalized
	// addresses are refused rather than guessed at.
	addrSpec = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+/=?^_`{|}~-]+(\\.[A-Za-z0-9!#$%&'*+/=?^_`{|}~-]+)*@[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$")
	// pattern is one allowed_recipients entry.
	pattern  = regexp.MustCompile(`^(\*|\*@(\*\.)?[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*)$`)
	heloName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$|^\[[0-9A-Fa-f:.IPv]+\]$`)
)

// parseAddress reads "address" or "Name <address>". what names the value in
// an error; the value itself is not echoed past its address.
func parseAddress(what, s string) (*mail.Address, error) {
	if strings.ContainsAny(s, "\r\n\x00") {
		return nil, fmt.Errorf("%s: an address is one line: it has a line break", what)
	}
	a, err := mail.ParseAddress(strings.TrimSpace(s))
	if err != nil {
		return nil, fmt.Errorf(`%s: %q is not an address: write "ana@example.com" or "Ana <ana@example.com>"`, what, s)
	}
	if !addrSpec.MatchString(a.Address) {
		return nil, fmt.Errorf("%s: %q is not an address this package sends to: plain ASCII name@domain only", what, a.Address)
	}
	return a, nil
}

func stringProp(p property) (string, error) {
	var s string
	if err := json.Unmarshal(p.Value, &s); err != nil {
		return "", fmt.Errorf("%s must be a string", p.Name)
	}
	return s, nil
}

// portProp reads a port: a number, or a string holding one (env(...)).
func portProp(p property) (int, error) {
	var v any
	_ = json.Unmarshal(p.Value, &v)
	f := math.NaN()
	switch n := v.(type) {
	case float64:
		f = n
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
			f = float64(i)
		}
	}
	if !(f >= 1 && f <= 65535) || f != math.Trunc(f) {
		return 0, fmt.Errorf("port must be a whole number from 1 to 65535")
	}
	return int(f), nil
}

func patternsProp(p property) ([]string, error) {
	var list []string
	if err := json.Unmarshal(p.Value, &list); err != nil {
		return nil, fmt.Errorf("allowed_recipients must be a list of strings")
	}
	out := make([]string, 0, len(list))
	for _, s := range list {
		s = strings.ToLower(strings.TrimSpace(s))
		if !pattern.MatchString(s) && (strings.Contains(s, "*") || !addrSpec.MatchString(s)) {
			return nil, fmt.Errorf(`allowed_recipients: %q is not an address, "*@domain", "*@*.domain" or "*"`, s)
		}
		out = append(out, s)
	}
	return out, nil
}

// durationOf reads a duration: a duration literal (`timeout: 10s`), which the
// host evaluates to a Go time.Duration and so arrives as a JSON number of
// nanoseconds, or a string ("10s", e.g. from env(...)). 0, null and a blank
// string mean "use the default". The same rules as mhl.mcp's.
func durationOf(what string, raw json.RawMessage) (time.Duration, error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0, fmt.Errorf("%s must be a duration", what)
	}
	switch d := v.(type) {
	case nil:
		return 0, nil
	case float64:
		if d < 0 || d >= math.MaxInt64 {
			return 0, fmt.Errorf("%s must be a positive duration", what)
		}
		return time.Duration(d), nil
	case string:
		text := strings.TrimSpace(d)
		if text == "" {
			return 0, nil
		}
		parsed, err := time.ParseDuration(text)
		if err != nil || parsed < 0 {
			return 0, fmt.Errorf("%s: %q is not a duration (write 30s, or a string such as \"30s\")", what, d)
		}
		return parsed, nil
	}
	return 0, fmt.Errorf("%s must be a duration", what)
}
