package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// operations are what the extension serves, with each one's parameters in
// positional order.
var operations = map[string][]string{
	"open":       {"url"},
	"snapshot":   {},
	"click":      {"ref"},
	"type":       {"ref", "text", "submit"},
	"screenshot": {"path", "full_page"},
	"login":      {"url", "until", "wait"},
	"close":      {},
}

// operation runs one call.
func operation(ctx context.Context, all *sessions, p callParams) (any, error) {
	params, ok := operations[p.Operation]
	if !ok {
		return nil, fmt.Errorf("unknown operation %q: this extension serves open, snapshot, click, type, screenshot, login and close", p.Operation)
	}
	if len(p.Args) > len(params) {
		return nil, fmt.Errorf("%s takes at most %d arguments, not %d", p.Operation, len(params), len(p.Args))
	}
	for name := range p.NamedArgs {
		if !slices.Contains(params, name) {
			return nil, fmt.Errorf("%s has no argument %q", p.Operation, name)
		}
	}
	cfg, err := readConfig(p.Declaration)
	if err != nil {
		return nil, err
	}
	// Arguments are checked before a browser is started or waited for.
	run, limit, err := prepare(cfg, p)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	fail := func(err error) error {
		if errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("timed out after %s: %w", limit, err)
		}
		return err
	}
	s, err := all.take(ctx, cfg.key())
	if err != nil {
		return nil, fail(err)
	}
	defer s.give(cfg.IdleTimeout)

	open := s.isOpen()
	switch {
	case p.Operation == "login": // starts its own window
	case p.Operation == "close":
		s.shut()
		return open, nil
	case !open && p.Operation != "open":
		// An empty browser would answer with a blank page and hide the loss.
		return nil, fmt.Errorf("no page is open in session %q: call open first (a browser lasts until close, idle_timeout or the end of the mhl command)", cfg.Session)
	case !open:
		if err := s.start(ctx, cfg); err != nil {
			return nil, fail(err)
		}
	case s.signedOut != "" && p.Operation != "open":
		return nil, signedOutError(s.signedOut)
	}

	s.signedOut = ""
	if s.proxy != nil {
		s.proxy.takeRefused()
		s.proxy.takeFailed()
	}
	res, err := run(ctx, s)
	if text, ok := res.(string); ok && err == nil && p.Operation != "login" && p.Operation != "screenshot" {
		if host := cfg.atLogin(pageURL(text)); host != "" {
			res, err = leaveLogin(ctx, s, cfg, host)
			if err == nil && p.Operation == "snapshot" {
				res, err = run(ctx, s)
			}
		}
	}
	if err != nil {
		return nil, fail(err)
	}
	return res, nil
}

// explain adds to a failure what the proxy knows of it: the browser only says
// that a connection did not work.
func explain(s *session, err error) error {
	if s.proxy == nil {
		return err
	}
	if refused := s.proxy.takeRefused(); len(refused) > 0 {
		err = fmt.Errorf("%w (refused, not in allowed_hosts: %s)", err, strings.Join(refused, ", "))
	}
	failed := s.proxy.takeFailed()
	for _, host := range slices.Sorted(maps.Keys(failed)) {
		err = fmt.Errorf("%w (%s not reached: %s)", err, host, failed[host])
	}
	return err
}

type action func(context.Context, *session) (any, error)

// prepare reads the call's arguments and returns what it does with the browser
// and how long it may take.
func prepare(cfg config, p callParams) (action, time.Duration, error) {
	if p.Operation == "login" {
		return prepareLogin(cfg, p)
	}
	run, err := prepareAction(cfg, p)
	return func(ctx context.Context, s *session) (any, error) {
		res, err := run(ctx, s)
		if err != nil {
			err = explain(s, err)
		}
		return res, err
	}, cfg.Timeout, err
}

func prepareLogin(cfg config, p callParams) (action, time.Duration, error) {
	if cfg.StorageState == "" {
		return nil, 0, fmt.Errorf(`login needs storage_state: in %s, the file to save the login to`, cfg.Name)
	}
	var urls [2]*url.URL
	for i, name := range operations["login"][:2] {
		raw, _ := p.arg(name, i)
		var v string
		if json.Unmarshal(raw, &v) != nil {
			return nil, 0, fmt.Errorf("login: %s must be a string", name)
		}
		if err := checkURL(cfg, v); err != nil {
			return nil, 0, fmt.Errorf("login: %s: %w", name, err)
		}
		urls[i], _ = url.Parse(v)
	}
	wait := defaultLoginWait
	if raw, ok := p.arg("wait", 2); ok {
		if err := durationOf("login: wait", raw, &wait); err != nil {
			return nil, 0, err
		}
	}
	return func(ctx context.Context, s *session) (any, error) { return login(ctx, s, cfg, urls[0], urls[1]) }, wait, nil
}

func prepareAction(cfg config, p callParams) (action, error) {
	var err error
	str := func(name string, pos int) (v string) {
		raw, ok := p.arg(name, pos)
		if err == nil && (!ok || json.Unmarshal(raw, &v) != nil) {
			err = fmt.Errorf("%s: %s must be a string", p.Operation, name)
		}
		return v
	}
	flag := func(name string, pos int) (v bool) {
		raw, ok := p.arg(name, pos)
		if err == nil && ok && json.Unmarshal(raw, &v) != nil {
			err = fmt.Errorf("%s: %s must be true or false", p.Operation, name)
		}
		return v
	}

	switch p.Operation {
	case "open":
		target := str("url", 0)
		if err == nil {
			if err = checkURL(cfg, target); err != nil {
				err = fmt.Errorf("open: %w", err)
			}
		}
		return navigate(cfg, target), err
	case "snapshot":
		return tool("browser_snapshot", map[string]any{}), nil
	case "click":
		args := map[string]any{"target": str("ref", 0)}
		return tool("browser_click", args), err
	case "type":
		args := map[string]any{"target": str("ref", 0), "text": str("text", 1), "submit": flag("submit", 2)}
		return tool("browser_type", args), err
	case "screenshot":
		path, full := str("path", 0), flag("full_page", 1)
		if err != nil {
			return nil, err
		}
		return screenshot(path, full)
	}
	return nil, nil // close
}

func checkURL(cfg config, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return errors.New("it must be an http or https address, e.g. https://example.com")
	}
	if !cfg.Allowed.allows(u.Hostname()) {
		return fmt.Errorf("%s is not in allowed_hosts", u.Hostname())
	}
	return nil
}

// navigate goes to target. A redirect to a refused host over http ends on the
// proxy's own 403 page, which must not pass for the page asked for (over https
// the navigation itself fails).
func navigate(cfg config, target string) action {
	return func(ctx context.Context, s *session) (any, error) {
		text, err := s.server.tool(ctx, "browser_navigate", map[string]any{"url": target})
		if err != nil {
			return nil, err
		}
		if u, err := url.Parse(pageURL(text)); err == nil && u.Hostname() != "" {
			if !cfg.Allowed.allows(u.Hostname()) {
				return nil, fmt.Errorf("%s redirected to %s", target, u.Hostname())
			}
			// The same for a page that is the proxy's own 502.
			if why := s.proxy.takeFailed()[u.Hostname()]; why != "" && strings.Contains(text, "- HTTP status: 502") {
				return nil, fmt.Errorf("%s was not reached: %s", u.Hostname(), why)
			}
		}
		return text, nil
	}
}

func tool(name string, args map[string]any) action {
	return func(ctx context.Context, s *session) (any, error) {
		text, err := s.server.tool(ctx, name, args)
		if err == nil && text == "" {
			text = "ok"
		}
		return text, err
	}
}

// screenshot has the server write into the session's directory, the only one
// it may, and copies the picture to path.
func screenshot(path string, full bool) (action, error) {
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".png" && ext != ".jpeg" && ext != ".jpg" {
		return nil, errors.New("screenshot: path must end in .png or .jpeg")
	}
	return func(ctx context.Context, s *session) (any, error) {
		name := "shot" + ext
		if _, err := s.server.tool(ctx, "browser_take_screenshot", map[string]any{"filename": name, "fullPage": full}); err != nil {
			return nil, err
		}
		data, err := os.ReadFile(filepath.Join(s.dir, name))
		if err != nil {
			return nil, fmt.Errorf("screenshot: %w", err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return nil, fmt.Errorf("screenshot: %w", err)
		}
		return path, nil
	}, nil
}
