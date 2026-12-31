package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// operations are what the extension serves, with each one's parameters in
// positional order.
var operations = map[string][]string{
	"open":       {"url"},
	"snapshot":   {},
	"click":      {"ref"},
	"type":       {"ref", "text", "submit"},
	"screenshot": {"path", "full_page"},
	"close":      {},
}

// operation runs one call.
func operation(ctx context.Context, all *sessions, p callParams) (any, error) {
	params, ok := operations[p.Operation]
	if !ok {
		return nil, fmt.Errorf("unknown operation %q: this extension serves open, snapshot, click, type, screenshot and close", p.Operation)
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
	run, err := prepare(cfg, p)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	s, err := all.take(ctx, cfg.key())
	if err != nil {
		return nil, timeoutError(cfg, err)
	}
	defer s.give(cfg.IdleTimeout)

	open := s.isOpen()
	switch {
	case p.Operation == "close":
		s.shut()
		return open, nil
	case !open && p.Operation != "open":
		// An empty browser would answer with a blank page and hide the loss.
		return nil, fmt.Errorf("no page is open in session %q: call open first (a browser lasts until close, idle_timeout or the end of the mhl command)", cfg.Session)
	case !open:
		if err := s.start(ctx, cfg); err != nil {
			return nil, timeoutError(cfg, err)
		}
	}

	s.proxy.takeRefused()
	res, err := run(ctx, s)
	if err != nil {
		err = timeoutError(cfg, err)
		if refused := s.proxy.takeRefused(); len(refused) > 0 {
			err = fmt.Errorf("%w (refused, not in allowed_hosts: %s)", err, strings.Join(refused, ", "))
		}
		return nil, err
	}
	return res, nil
}

func timeoutError(cfg config, err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("timed out after %s: %w", cfg.Timeout, err)
	}
	return err
}

type action func(context.Context, *session) (any, error)

// prepare reads the call's arguments and returns what it does with the browser.
func prepare(cfg config, p callParams) (action, error) {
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
			err = checkURL(cfg, target)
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
		return errors.New("open: url must be an http or https address, e.g. https://example.com")
	}
	if !cfg.Allowed.allows(u.Hostname()) {
		return fmt.Errorf("open: %s is not in allowed_hosts", u.Hostname())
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
		if _, after, ok := strings.Cut(text, "- Page URL: "); ok {
			line, _, _ := strings.Cut(after, "\n")
			if u, err := url.Parse(line); err == nil && u.Hostname() != "" && !cfg.Allowed.allows(u.Hostname()) {
				return nil, fmt.Errorf("%s redirected to %s", target, u.Hostname())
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
