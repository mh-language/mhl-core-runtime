package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// sessions are the browsers this process keeps, by config.key. The host keeps
// one process per mhl command, so they last from step to step, and under
// `mhl serve` from run to run.
type sessions struct {
	mu     sync.Mutex
	byKey  map[string]*session
	closed bool
}

// session is one browser: its server, its proxy and the temporary directory
// the server runs in, the only one it may write to.
type session struct {
	turn chan struct{} // holds one token; a call takes it for as long as it runs

	// Owned by whoever holds the token.
	server *mcpServer
	proxy  *filterProxy
	dir    string
	// signedOut is the login page's host once the saved login has expired.
	signedOut string
	idle      *time.Timer
	used      int // calls so far, so that a late idle timer sees it lost the race
}

func newSessions() *sessions { return &sessions{byKey: map[string]*session{}} }

// take returns the session of key once no other call is using it.
func (all *sessions) take(ctx context.Context, key string) (*session, error) {
	all.mu.Lock()
	if all.closed {
		all.mu.Unlock()
		return nil, errors.New("the extension is stopping")
	}
	s := all.byKey[key]
	if s == nil {
		s = &session{turn: make(chan struct{}, 1)}
		s.turn <- struct{}{}
		all.byKey[key] = s
	}
	all.mu.Unlock()
	select {
	case <-s.turn:
		s.used++
		if s.idle != nil {
			s.idle.Stop()
		}
		return s, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("waiting for the session's previous call: %w", ctx.Err())
	}
}

// give ends a call's turn and starts the idle clock.
func (s *session) give(idle time.Duration) {
	if s.server != nil {
		used := s.used
		s.idle = time.AfterFunc(idle, func() {
			<-s.turn
			if s.used == used {
				s.shut()
			}
			s.turn <- struct{}{}
		})
	}
	s.turn <- struct{}{}
}

// isOpen reports whether the browser is there, and cleans up after one whose
// server has died.
func (s *session) isOpen() bool {
	if s.server != nil && !s.server.running() {
		s.shut()
	}
	return s.server != nil
}

// start launches the proxy and the server; the server starts the browser on
// the first tool call.
func (s *session) start(ctx context.Context, cfg config) (err error) {
	defer func() {
		if err != nil {
			s.shut()
		}
	}()
	if s.dir, err = os.MkdirTemp("", "mhl-browser-"); err != nil {
		return err
	}
	if s.proxy, err = startProxy(cfg.Allowed, cfg.Upstream); err != nil {
		return err
	}
	// WebRTC sends UDP around a proxy unless told not to.
	conf, _ := json.Marshal(map[string]any{"browser": map[string]any{"launchOptions": map[string]any{
		"args": []string{"--webrtc-ip-handling-policy=disable_non_proxied_udp", "--force-webrtc-ip-handling-policy"},
	}}})
	confPath := filepath.Join(s.dir, "config.json")
	if err = os.WriteFile(confPath, conf, 0o600); err != nil {
		return err
	}
	argv, err := serverCommand(cfg.Server)
	if err != nil {
		return err
	}
	argv = append(argv,
		"--config", confPath, "--browser", cfg.Browser, "--isolated",
		// <-loopback>: Chrome otherwise reaches this machine without the proxy.
		"--proxy-server", s.proxy.url(), "--proxy-bypass", "<-loopback>",
		"--output-dir", s.dir, "--snapshot-mode", "none", "--image-responses", "omit", "--codegen", "none", "--no-webmcp",
	)
	if cfg.Headless {
		argv = append(argv, "--headless")
	}
	if cfg.StorageState != "" {
		path, err := filepath.Abs(cfg.StorageState) // the server runs in s.dir
		if err != nil {
			return err
		}
		if err := checkSavedLogin(path); err != nil {
			return err
		}
		argv = append(argv, "--storage-state", path)
	}
	s.server, err = startServer(ctx, argv, s.dir)
	return err
}

// serverCommand returns the server: command with its relative paths made
// absolute: they are the project's, and the server runs in another directory.
// A bare name (npx) is left to PATH, and an argument is a path only when it
// starts with ./ or ../, as "@playwright/mcp" is not one.
func serverCommand(server []string) ([]string, error) {
	argv := slices.Clone(server)
	for i, a := range argv {
		slashed := filepath.ToSlash(a)
		relative := strings.HasPrefix(slashed, "./") || strings.HasPrefix(slashed, "../") ||
			(i == 0 && strings.Contains(slashed, "/"))
		if !relative || filepath.IsAbs(a) {
			continue
		}
		abs, err := filepath.Abs(a)
		if err != nil {
			return nil, err
		}
		argv[i] = abs
	}
	return argv, nil
}

// shut closes the browser and removes everything the session had.
func (s *session) shut() {
	if s.idle != nil {
		s.idle.Stop()
	}
	if s.server != nil {
		s.server.stop()
	}
	if s.proxy != nil {
		s.proxy.close()
	}
	if s.dir != "" {
		_ = os.RemoveAll(s.dir)
	}
	s.server, s.proxy, s.dir, s.signedOut = nil, nil, "", ""
}

// closeAll closes every browser at once. Calls must have ended.
func (all *sessions) closeAll() {
	all.mu.Lock()
	all.closed = true
	list := all.byKey
	all.byKey = map[string]*session{}
	all.mu.Unlock()
	var wg sync.WaitGroup
	for _, s := range list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-s.turn
			s.shut()
			s.turn <- struct{}{}
		}()
	}
	wg.Wait()
}
