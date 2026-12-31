package main

import (
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

// corporate is a proxy that wants ana:s3cret and sends every connection to
// site, whatever its name, as only it can resolve the names.
func corporate(t *testing.T, plain, secure string) (*httptest.Server, *atomic.Int32) {
	var used atomic.Int32
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("ana:s3cret"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != want {
			w.Header().Set("Proxy-Authenticate", "Negotiate")
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		used.Add(1)
		if r.Method != http.MethodConnect {
			req, _ := http.NewRequest(r.Method, plain, nil)
			req.Host = r.Host
			resp, err := http.DefaultTransport.RoundTrip(req)
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			_, _ = io.Copy(w, resp.Body)
			return
		}
		up, err := net.Dial("tcp", secure)
		if err != nil {
			t.Error(err)
			return
		}
		defer up.Close()
		down, buf, _ := http.NewResponseController(w).Hijack()
		defer down.Close()
		_, _ = io.WriteString(down, "HTTP/1.1 200 OK\r\n\r\n")
		go func() { _, _ = io.Copy(up, buf) }()
		_, _ = io.Copy(down, up)
	}))
	t.Cleanup(srv.Close)
	return srv, &used
}

func TestCorporateProxy(t *testing.T) {
	page := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "hello "+r.Host) })
	plain, secure := httptest.NewServer(page), httptest.NewTLSServer(page)
	defer plain.Close()
	defer secure.Close()
	corp, used := corporate(t, plain.URL, secure.Listener.Addr().String())
	address := strings.TrimPrefix(corp.URL, "http://")

	get := func(proxy, target string) (int, string, *filterProxy) {
		t.Helper()
		up, err := readUpstream(proxy, hostList{"direct.invalid"})
		if err != nil {
			t.Fatal(err)
		}
		p, err := startProxy(hostList{"example.com", "direct.invalid", "127.0.0.1"}, up)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.close)
		via, _ := url.Parse(p.url())
		tr := secure.Client().Transport.(*http.Transport).Clone() // trusts example.com's certificate
		tr.Proxy = http.ProxyURL(via)
		resp, err := (&http.Client{Transport: tr}).Get(target)
		if err != nil {
			return 0, err.Error(), p
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b), p
	}

	good := "http://ana:s3cret@" + address
	for _, scheme := range []string{"http", "https"} {
		before := used.Load()
		if code, body, _ := get(good, scheme+"://example.com/"); code != 200 || body != "hello example.com" || used.Load() != before+1 {
			t.Errorf("%s through the proxy = %d %q", scheme, code, body)
		}
		// allowed_hosts still comes first.
		if code, _, _ := get(good, scheme+"://evil.test/"); code == 200 || used.Load() != before+1 {
			t.Errorf("%s to a refused host reached the proxy", scheme)
		}
		_, _, p := get("http://ana:wrong@"+address, scheme+"://example.com/")
		why := p.takeFailed()["example.com"]
		if !strings.Contains(why, "wants a login") || strings.Contains(why, "wrong") {
			t.Errorf("%s with a refused login: %q", scheme, why)
		}
	}
	before := used.Load()
	if code, _, _ := get(good, plain.URL); code != 200 || used.Load() != before {
		t.Error("this machine was reached through the proxy")
	}
	if get(good, "https://direct.invalid/"); used.Load() != before {
		t.Error("a no_proxy host was reached through the proxy")
	}
}

func TestReadUpstream(t *testing.T) {
	for _, bad := range []string{"proxy.example.com:3128", "socks5://ana:s3cret@p:1", "http://", "http://ana:s3cret@p:x"} {
		if _, err := readUpstream(bad, nil); err == nil || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("readUpstream(%q) = %v", bad, err)
		}
	}
	_, err := readUpstream("", hostList{"a"})
	wantErr(t, err, "no_proxy goes with")
}

func TestProxyKeepsOneBrowser(t *testing.T) {
	all := newTestSessions(t)
	over := props{"proxy": "http://ana:s3cret@proxy.example.com:3128"}
	must(t, all, over, "open", "https://example.com")
	must(t, all, over, "snapshot")
}
