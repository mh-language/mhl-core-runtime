package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// proxyDirect is the proxy: value that ignores the environment's proxy.
const proxyDirect = "direct"

// upstream decides which proxy of the network, if any, a connection goes
// through once allowed_hosts has let it pass.
type upstream struct {
	direct bool
	proxy  *url.URL // nil: the environment's, HTTPS_PROXY / HTTP_PROXY / NO_PROXY
	except hostList // hosts proxy is not used for
}

func readUpstream(proxy string, except hostList) (upstream, error) {
	proxy = strings.TrimSpace(proxy)
	if proxy == "" || proxy == proxyDirect {
		if len(except) > 0 {
			return upstream{}, errors.New("no_proxy goes with a proxy: address; the environment's proxy reads NO_PROXY")
		}
		return upstream{direct: proxy == proxyDirect}, nil
	}
	u, err := url.Parse(proxy)
	if err != nil || u.Hostname() == "" || !proxyScheme(u) {
		// The value is not shown: it may hold a password.
		return upstream{}, errors.New(`proxy must be an http:// or https:// address, e.g. "http://proxy.example.com:3128", or "direct"`)
	}
	return upstream{proxy: u, except: except}, nil
}

// key is what tells one upstream from another in config.key.
func (up upstream) key() []any {
	address := ""
	if up.proxy != nil {
		address = up.proxy.String()
	}
	return []any{up.direct, address, up.except}
}

func proxyScheme(u *url.URL) bool { return u.Scheme == "http" || u.Scheme == "https" }

// forURL returns the proxy to reach target through; nil is none. Its errors
// never show the proxy's address, which may hold a password.
func (up upstream) forURL(target *url.URL) (*url.URL, error) {
	if up.direct {
		return nil, nil
	}
	if up.proxy == nil {
		u, err := http.ProxyFromEnvironment(&http.Request{URL: target})
		if err != nil || (u != nil && !proxyScheme(u)) {
			return nil, errors.New("the environment's proxy is not an http:// or https:// address")
		}
		return u, nil
	}
	host := target.Hostname()
	ip := net.ParseIP(host)
	if strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback()) || up.except.allows(host) {
		return nil, nil
	}
	return up.proxy, nil
}

// bufferedConn is a connection of which r may already have read a part.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c bufferedConn) Read(b []byte) (int, error) { return c.r.Read(b) }

// dial opens a tunnel to addr (host:port), through the network's proxy when
// there is one for it.
func (up upstream) dial(ctx context.Context, d *net.Dialer, addr string) (net.Conn, error) {
	via, err := up.forURL(&url.URL{Scheme: "https", Host: addr})
	if err != nil {
		return nil, err
	}
	if via == nil {
		return d.DialContext(ctx, "tcp", addr)
	}

	port := via.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[via.Scheme]
	}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(via.Hostname(), port))
	if err != nil {
		return nil, fmt.Errorf("the network's proxy: %w", err)
	}
	// Ends the handshakes below when the call does.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if via.Scheme == "https" {
		conn = tls.Client(conn, &tls.Config{ServerName: via.Hostname()})
	}
	header := http.Header{}
	if via.User != nil {
		pass, _ := via.User.Password()
		header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(via.User.Username()+":"+pass)))
	}
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: addr}, Host: addr, Header: header}
	r := bufio.NewReader(conn)
	if err = req.Write(conn); err == nil {
		var resp *http.Response
		if resp, err = http.ReadResponse(r, req); err == nil && resp.StatusCode != http.StatusOK {
			err = proxyStatus(resp)
		}
	}
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("the network's proxy: %w", err)
	}
	return bufferedConn{conn, r}, nil
}

func proxyStatus(resp *http.Response) error {
	if resp.StatusCode != http.StatusProxyAuthRequired {
		return fmt.Errorf("it answered %s", resp.Status)
	}
	wants := "a login" // over plain http, the kind is gone by now
	if kinds := resp.Header.Values("Proxy-Authenticate"); len(kinds) > 0 {
		for i, h := range kinds {
			kinds[i], _, _ = strings.Cut(h, " ")
		}
		wants += " (" + strings.Join(kinds, ", ") + ")"
	}
	return fmt.Errorf("it wants %s; this package sends the user and password of the proxy's address, as Basic only", wants)
}
