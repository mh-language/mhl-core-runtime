package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"sync"
	"time"
)

// filterProxy is the browser's only way to the network: an HTTP proxy on a
// loopback port that forwards to the hosts of allowed and refuses the rest. The
// server's own --allowed-origins is documented as no security boundary, and
// does not see redirects; here every connection is checked.
type filterProxy struct {
	allowed hostList
	ln      net.Listener
	srv     *http.Server
	forward *httputil.ReverseProxy
	up      upstream
	dialer  net.Dialer

	mu      sync.Mutex
	refused []string              // hosts refused since the last takeRefused
	failed  map[string]string     // why a host was not reached, since the last takeFailed
	tunnels map[net.Conn]struct{} // both ends of open CONNECT tunnels
	closed  bool
}

func startProxy(allowed hostList, up upstream) (*filterProxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("starting the filtering proxy: %w", err)
	}
	p := &filterProxy{
		allowed: allowed, up: up, ln: ln, tunnels: map[net.Conn]struct{}{}, failed: map[string]string{},
		dialer: net.Dialer{Timeout: 30 * time.Second},
	}
	p.forward = &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			// The address checked is the address dialled; Host follows it, so
			// the two can't name different sites.
			r.Out.Host = r.In.URL.Host
		},
		Transport: &http.Transport{
			DialContext: p.dialer.DialContext,
			Proxy:       func(r *http.Request) (*url.URL, error) { return up.forURL(r.URL) },
		},
		ModifyResponse: func(resp *http.Response) error {
			// Passed on, the browser would take it for a question of this proxy.
			if resp.StatusCode == http.StatusProxyAuthRequired {
				return fmt.Errorf("the network's proxy: %w", proxyStatus(resp))
			}
			return nil
		},
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			p.noteFailed(r.URL.Hostname(), err)
			http.Error(w, "mhl.browser.playwright: "+err.Error(), http.StatusBadGateway)
		},
	}
	p.srv = &http.Server{Handler: p, ReadHeaderTimeout: 30 * time.Second}
	go func() { _ = p.srv.Serve(ln) }()
	return p, nil
}

func (p *filterProxy) url() string { return "http://" + p.ln.Addr().String() }

func (p *filterProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	target := r.URL
	if r.Method == http.MethodConnect {
		target = &url.URL{Host: r.Host}
	} else if r.URL.Scheme != "http" || r.URL.Host == "" {
		http.Error(w, "mhl.browser.playwright: not a proxy request", http.StatusBadRequest)
		return
	}
	host := target.Hostname()
	if !p.allowed.allows(host) {
		p.noteRefused(host)
		http.Error(w, fmt.Sprintf("mhl.browser.playwright: %s is not in allowed_hosts", host), http.StatusForbidden)
		return
	}
	if r.Method == http.MethodConnect {
		p.tunnel(w, r)
		return
	}
	p.forward.ServeHTTP(w, r)
}

// tunnel serves CONNECT: https and web sockets.
func (p *filterProxy) tunnel(w http.ResponseWriter, r *http.Request) {
	up, err := p.up.dial(r.Context(), &p.dialer, r.Host)
	if err != nil {
		p.noteFailed(r.URL.Hostname(), err)
		http.Error(w, "mhl.browser.playwright: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer up.Close()
	down, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer down.Close()
	if !p.track(up, down) {
		return
	}
	defer p.untrack(up, down)
	if _, err := io.WriteString(down, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	go func() {
		_, _ = io.Copy(up, buf)
		if c, ok := up.(*net.TCPConn); ok {
			_ = c.CloseWrite()
		}
	}()
	_, _ = io.Copy(down, up)
}

func (p *filterProxy) track(conns ...net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	for _, c := range conns {
		p.tunnels[c] = struct{}{}
	}
	return true
}

func (p *filterProxy) untrack(conns ...net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range conns {
		delete(p.tunnels, c)
	}
}

func (p *filterProxy) noteRefused(host string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	// Bounded: a page can ask for any number of names.
	if len(p.refused) < 10 && !slices.Contains(p.refused, host) {
		p.refused = append(p.refused, host)
	}
}

func (p *filterProxy) noteFailed(host string, err error) {
	if errors.Is(err, context.Canceled) { // the browser gave up on it
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.failed) < 10 {
		p.failed[host] = err.Error()
	}
}

// takeFailed returns the hosts not reached since the last call to it, and why.
func (p *filterProxy) takeFailed() map[string]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	f := p.failed
	p.failed = map[string]string{}
	return f
}

// takeRefused returns the hosts refused since the last call to it.
func (p *filterProxy) takeRefused() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.refused
	p.refused = nil
	return r
}

func (p *filterProxy) close() {
	_ = p.srv.Close() // does not reach hijacked connections
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for c := range p.tunnels {
		_ = c.Close()
	}
}
