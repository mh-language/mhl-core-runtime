package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const defaultLoginWait = 5 * time.Minute

// Variables for the tests.
var (
	// loginPoll is how often login looks at where the person is.
	loginPoll = time.Second
	// signInGrace is how long a page of login_pages may stay before it means
	// signed out: an SSO with a valid login passes through its own pages.
	signInGrace = 10 * time.Second
)

// checkSavedLogin makes sure path holds a login only its owner can read.
func checkSavedLogin(path string) error {
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("there is no saved login at %s: call login first, on a machine with a screen", path)
	case err != nil:
		return fmt.Errorf("storage_state: %w", err)
	case !info.Mode().IsRegular():
		return fmt.Errorf("storage_state: %s is not a file", path)
	case runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0:
		return fmt.Errorf("storage_state: other users can read %s, which is as good as a password: chmod 600 it", path)
	}
	return nil
}

// login opens a window at start and waits for a person to sign in, until the
// browser is at a page under until; then it saves the cookies and local
// storage to cfg.StorageState. The session's browser is closed before and
// after, so that the next open uses the new login.
func login(ctx context.Context, s *session, cfg config, start, until *url.URL) (_ any, err error) {
	s.shut()
	defer func() {
		if err != nil {
			err = explain(s, err)
		}
		s.shut()
	}()
	window := cfg
	window.Headless = false
	window.StorageState = "" // start from no login: the old one may be the problem
	if err := s.start(ctx, window); err != nil {
		return nil, err
	}
	if _, err := s.server.tool(ctx, "browser_navigate", map[string]any{"url": start.String()}); err != nil {
		return nil, err
	}

	at, arrived := "", 0
	// Twice in a row: an application may show its page for a moment before it
	// sends the browser to the login.
	for arrived < 2 {
		select {
		case <-ctx.Done():
			if at != "" {
				return nil, fmt.Errorf("the login did not get to %s, and stopped at %s: %w", until.Host+until.Path, at, ctx.Err())
			}
			return nil, ctx.Err()
		case <-time.After(loginPoll):
		}
		var pages []string // an SSO may open its own window
		if err := s.server.run(ctx, "async page => page.context().pages().map(p => p.url())", &pages); err != nil {
			if ctx.Err() != nil {
				continue
			}
			return nil, err
		}
		here, open := false, false
		for _, p := range pages {
			u, err := url.Parse(p)
			if err != nil || u.Host == "" {
				continue
			}
			open = true
			at = u.Host // no more than the host: the address may hold a token
			here = here || under(u, until)
		}
		switch {
		case !open:
			return nil, errors.New("the window was closed before the login ended")
		case here:
			arrived++
		default:
			arrived = 0
		}
	}

	tmp := filepath.Join(s.dir, "login.json")
	path, _ := json.Marshal(tmp)
	// Some applications keep in IndexedDB keys that can't be exported.
	code := fmt.Sprintf(`async page => {
  const c = page.context(), path = %s;
  try { await c.storageState({ path, indexedDB: true }); } catch { await c.storageState({ path }); }
  return true;
}`, path)
	var saved bool
	if err := s.server.run(ctx, code, &saved); err != nil {
		return nil, fmt.Errorf("saving the login: %w", err)
	}
	if err := saveLogin(tmp, cfg.StorageState); err != nil {
		return nil, fmt.Errorf("saving the login: %w", err)
	}
	return cfg.StorageState, nil
}

// saveLogin puts from's content at path at once, readable by its owner only.
func saveLogin(from, path string) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".login-*") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// under reports whether u is until or a page below it.
func under(u, until *url.URL) bool {
	if !strings.EqualFold(u.Host, until.Host) || u.Scheme != until.Scheme {
		return false
	}
	return pathUnder(u.Path, until.Path)
}

func pathUnder(path, base string) bool {
	base = strings.TrimSuffix(base, "/")
	return base == "" || path == base || strings.HasPrefix(path, base+"/")
}

// loginPage is one entry of login_pages: a host pattern and, optionally, a path.
type loginPage struct {
	Host hostList
	Path string
}

func loginPagesProp(p property) ([]loginPage, error) {
	var list []string
	if err := decode(p.Name, p.Value, &list, "a list of strings"); err != nil {
		return nil, err
	}
	var out []loginPage
	for _, s := range list {
		host, path, _ := strings.Cut(strings.TrimSpace(s), "/")
		host = strings.ToLower(host)
		if host == "*" || !hostPattern.MatchString(host) {
			return nil, fmt.Errorf(`login_pages: %q is not a page: write "login.example.com" or "app.example.com/login", without a scheme`, s)
		}
		out = append(out, loginPage{Host: hostList{host}, Path: "/" + path})
	}
	return out, nil
}

// atLogin returns the host of the login page the browser is at, or "".
func (c config) atLogin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	for _, p := range c.LoginPages {
		if p.Host.allows(u.Hostname()) && pathUnder(u.Path, p.Path) {
			return u.Hostname()
		}
	}
	return ""
}

// pageURL reads the address in a reply of the server.
func pageURL(text string) string {
	_, after, _ := strings.Cut(text, "- Page URL: ")
	line, _, _ := strings.Cut(after, "\n")
	return line
}

// leaveLogin gives a browser that is at a login page the time an SSO takes to
// send it back, and returns the page it ends at. Still there, the login has
// expired: the session answers nothing more until open, so that a model can't
// type into a login page.
func leaveLogin(ctx context.Context, s *session, cfg config, host string) (string, error) {
	deadline := time.Now().Add(signInGrace)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(loginPoll / 2):
		}
		var at struct{ URL, Title string }
		if err := s.server.run(ctx, "async page => ({ url: page.url(), title: await page.title() })", &at); err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			continue // the page went away while it was read
		}
		if now := cfg.atLogin(at.URL); now != "" {
			host = now
			continue
		}
		return "### Page\n- Page URL: " + at.URL + "\n- Page Title: " + at.Title, nil
	}
	s.signedOut = host
	return "", signedOutError(host)
}

func signedOutError(host string) error {
	return fmt.Errorf("login expired: the browser was sent to sign in at %s; call login again, then open", host)
}
