package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMain runs the test binary as a fake Playwright MCP server when the
// declaration's server: asks for it, so no test needs Node or a browser.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && strings.HasPrefix(os.Args[1], "fake-server") {
		fakeServer(os.Args[1])
		return
	}
	os.Exit(m.Run())
}

// fakeServer remembers the page it was sent to, like the real one.
func fakeServer(mode string) {
	if mode == "fake-server-broken" {
		fmt.Fprintln(os.Stderr, "no Node here")
		os.Exit(3)
	}
	page, polls := "about:blank", 0
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		var m struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		_ = json.Unmarshal(in.Bytes(), &m)
		if m.ID == 0 {
			continue
		}
		text, isError := "", false
		switch a := m.Params.Arguments; m.Params.Name {
		case "browser_navigate":
			page = a["url"].(string)
			if strings.HasSuffix(page, "/redirect") {
				page = "http://evil.test/"
			}
			text = "### Page\n- Page URL: " + page
		case "browser_snapshot":
			text = fmt.Sprintf("### Page\n- Page URL: %s\npid=%d args=%s", page, os.Getpid(), strings.Join(os.Args, " "))
		case "browser_run_code_unsafe":
			text = "### Result\n" + fakeCode(a["code"].(string), &page, &polls) + "\n### Page"
		case "browser_click":
			switch a["target"] {
			case "slow":
				time.Sleep(300 * time.Millisecond)
			case "crash":
				os.Exit(1)
			default:
				text, isError = "### Error\nError: Ref not found", true
			}
		case "browser_take_screenshot":
			_ = os.WriteFile(a["filename"].(string), []byte("picture"), 0o600)
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{
			"isError": isError, "content": []any{map[string]any{"type": "text", "text": text}},
		}})
		fmt.Println(`{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}`)
		fmt.Println(string(out))
	}
}

// fakeCode answers the three functions login.go runs in the page. The page's
// path says what the person, or the SSO, does.
func fakeCode(code string, page *string, polls *int) string {
	*polls++
	if _, rest, ok := strings.Cut(code, "path = "); ok {
		var path string
		_ = json.NewDecoder(strings.NewReader(rest)).Decode(&path)
		_ = os.WriteFile(path, []byte(`{"cookies":[]}`), 0o644)
		return "true"
	}
	if *polls >= 3 {
		switch {
		case strings.HasSuffix(*page, "/signs-in"):
			*page = "https://app.example.com/home?code=SECRET"
		case strings.HasSuffix(*page, "/closes"):
			*page = "about:blank"
		case strings.HasSuffix(*page, "/bounce"):
			*page = "https://app.example.com/back"
		}
	}
	if strings.Contains(code, "title()") {
		return fmt.Sprintf(`{"url":%q,"title":"T"}`, *page)
	}
	return fmt.Sprintf("[%q]", *page)
}

type props map[string]any

func do(t *testing.T, all *sessions, over props, op string, args ...any) (any, error) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	all2 := props{"allowed_hosts": []string{"example.com"}, "server": []string{exe, "fake-server"}}
	for k, v := range over {
		all2[k] = v
	}
	p := callParams{Declaration: declaration{Name: "Chrome"}, Operation: op}
	for k, v := range all2 {
		if s, ok := v.(string); ok && k == "server" {
			v = []string{exe, s}
		}
		raw, _ := json.Marshal(v)
		p.Declaration.Props = append(p.Declaration.Props, property{Name: k, Value: raw})
	}
	for _, a := range args {
		raw, _ := json.Marshal(a)
		p.Args = append(p.Args, raw)
	}
	return operation(context.Background(), all, p)
}

func must(t *testing.T, all *sessions, over props, op string, args ...any) any {
	t.Helper()
	v, err := do(t, all, over, op, args...)
	if err != nil {
		t.Fatalf("%s: %v", op, err)
	}
	return v
}

func wantErr(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want it to contain %q", err, want)
	}
}

func newTestSessions(t *testing.T) *sessions {
	all := newSessions()
	t.Cleanup(all.closeAll)
	return all
}

func TestPageStaysOpenAndSessionsAreApart(t *testing.T) {
	t.Parallel()
	all := newTestSessions(t)
	a, b := props{"session": "a"}, props{"session": "b"}
	must(t, all, a, "open", "https://example.com/a")
	must(t, all, b, "open", "https://example.com/b")
	first := must(t, all, a, "snapshot").(string)
	if !strings.Contains(first, "example.com/a") {
		t.Fatalf("session a shows %q", first)
	}
	// A different timeout is the same browser.
	if again := must(t, all, props{"session": "a", "timeout": "5s"}, "snapshot"); again != first {
		t.Fatalf("second snapshot %q, want %q", again, first)
	}
	if other := must(t, all, b, "snapshot").(string); !strings.Contains(other, "example.com/b") {
		t.Fatalf("session b shows %q", other)
	}
	// Other rules are another browser.
	_, err := do(t, all, props{"session": "a", "allowed_hosts": []string{"*"}}, "snapshot")
	wantErr(t, err, "call open first")
}

func TestClose(t *testing.T) {
	t.Parallel()
	all := newTestSessions(t)
	if got := must(t, all, nil, "close"); got != false {
		t.Fatalf("close with no browser = %v", got)
	}
	must(t, all, nil, "open", "https://example.com")
	if got := must(t, all, nil, "close"); got != true {
		t.Fatalf("close = %v", got)
	}
	_, err := do(t, all, nil, "snapshot")
	wantErr(t, err, "no page is open")
}

func TestIdleTimeoutCloses(t *testing.T) {
	t.Parallel()
	all := newTestSessions(t)
	idle := props{"idle_timeout": "50ms"}
	must(t, all, idle, "open", "https://example.com")
	time.Sleep(400 * time.Millisecond)
	_, err := do(t, all, idle, "snapshot")
	wantErr(t, err, "no page is open")
}

func TestServerFailures(t *testing.T) {
	t.Parallel()
	all := newTestSessions(t)
	_, err := do(t, all, props{"server": "fake-server-broken"}, "open", "https://example.com")
	wantErr(t, err, "no Node here")

	must(t, all, nil, "open", "https://example.com")
	_, err = do(t, all, nil, "click", "e9")
	if err == nil || err.Error() != "Ref not found" {
		t.Fatalf("a tool's error = %v", err)
	}
	_, err = do(t, all, nil, "click", "crash")
	wantErr(t, err, "the server exited")
	_, err = do(t, all, nil, "snapshot")
	wantErr(t, err, "no page is open")
	must(t, all, nil, "open", "https://example.com") // and it recovers
}

func TestTimeoutKeepsTheSession(t *testing.T) {
	t.Parallel()
	all := newTestSessions(t)
	must(t, all, nil, "open", "https://example.com/kept")
	_, err := do(t, all, props{"timeout": "50ms"}, "click", "slow")
	wantErr(t, err, "timed out after 50ms")
	// The late reply to the click is not taken for the snapshot's.
	if got := must(t, all, nil, "snapshot").(string); !strings.Contains(got, "/kept") {
		t.Fatalf("snapshot after a timeout = %q", got)
	}
}

func TestConcurrentCallsShareOneBrowser(t *testing.T) {
	t.Parallel()
	all := newTestSessions(t)
	must(t, all, nil, "open", "https://example.com")
	want := must(t, all, nil, "snapshot")
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got, err := do(t, all, nil, "snapshot"); err != nil || got != want {
				t.Errorf("snapshot = %v, %v", got, err)
			}
		}()
	}
	wg.Wait()
}

func TestScreenshot(t *testing.T) {
	t.Parallel()
	all := newTestSessions(t)
	path := filepath.Join(t.TempDir(), "page.png")
	must(t, all, nil, "open", "https://example.com")
	if got := must(t, all, nil, "screenshot", path); got != path {
		t.Fatalf("screenshot = %v", got)
	}
	if b, _ := os.ReadFile(path); string(b) != "picture" {
		t.Fatalf("file = %q", b)
	}
	_, err := do(t, all, nil, "screenshot", "../x.sh")
	wantErr(t, err, "must end in .png")
}

func TestRefusedBeforeABrowserStarts(t *testing.T) {
	t.Parallel()
	all := newTestSessions(t)
	for _, c := range []struct {
		over props
		op   string
		args []any
		want string
	}{
		{nil, "open", []any{"https://evil.test"}, "evil.test is not in allowed_hosts"},
		{nil, "open", []any{"https://example.com@evil.test/"}, "evil.test is not in allowed_hosts"},
		{nil, "open", []any{"file:///etc/hosts"}, "http or https"},
		{nil, "open", nil, "url must be a string"},
		{nil, "click", nil, "ref must be a string"},
		{nil, "type", []any{"e1", 3}, "text must be a string"},
		{nil, "type", []any{"e1", "x", "yes"}, "submit must be true or false"},
		{nil, "snapshot", []any{"x"}, "at most 0 arguments"},
		{nil, "evaluate", nil, "unknown operation"},
		{props{"allowed_hosts": []string{}}, "snapshot", nil, "allowed_hosts is required"},
		{props{"allowed_hosts": []string{"https://example.com"}}, "snapshot", nil, "is not a host"},
		{props{"session": ""}, "snapshot", nil, "session must not be empty"},
		{props{"session": nil}, "snapshot", nil, "session must be a string"},
		{props{"browser": "firefox"}, "snapshot", nil, `"chrome" or "msedge"`},
	} {
		_, err := do(t, all, c.over, c.op, c.args...)
		wantErr(t, err, c.want)
	}
	if len(all.byKey) != 0 {
		t.Fatal("a refused call made a session")
	}
}

func TestRedirectToARefusedHostFails(t *testing.T) {
	t.Parallel()
	_, err := do(t, newTestSessions(t), nil, "open", "http://example.com/redirect")
	wantErr(t, err, "redirected to evil.test")
}

func TestServerPropertyLeavesTheDefault(t *testing.T) {
	t.Parallel()
	want := strings.Join(defaultServer, " ")
	_, _ = readConfig(declaration{Props: []property{{Name: "server", Value: json.RawMessage(`["a","b","c"]`)}}})
	if got := strings.Join(defaultServer, " "); got != want {
		t.Fatalf("default server is now %q", got)
	}
}

func TestServerCommand(t *testing.T) {
	t.Parallel()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	in := []string{"node_modules/.bin/x", "./cli.js", "../up.js", "@playwright/mcp@1", "a/b", "-y"}
	want := []string{filepath.Join(wd, "node_modules/.bin/x"), filepath.Join(wd, "cli.js"), filepath.Join(wd, "../up.js"), "@playwright/mcp@1", "a/b", "-y"}
	got, err := serverCommand(in)
	if err != nil || strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("serverCommand = %q, %v", got, err)
	}
	if in[0] != "node_modules/.bin/x" {
		t.Error("the declaration's list was changed")
	}
	if got, _ := serverCommand(defaultServer); strings.Join(got, " ") != strings.Join(defaultServer, " ") {
		t.Errorf("the default became %q", got)
	}
}

func TestDropConsoleLinks(t *testing.T) {
	t.Parallel()
	link := "- New console entries: ../x.log#L1"
	for in, want := range map[string]string{
		"page":                               "page",
		"page\n### Events\n" + link:          "page",
		"page\n### Events\n- Kept\n" + link:  "page\n### Events\n- Kept",
		"```\n### Events\n" + link + "\n```": "```\n### Events\n" + link + "\n```",
	} {
		if got := dropConsoleLinks(in); got != want {
			t.Errorf("dropConsoleLinks(%q) = %q", in, got)
		}
	}
}

func TestAllows(t *testing.T) {
	t.Parallel()
	l := hostList{"example.com", "*.example.org", "::1"}
	for host, want := range map[string]bool{
		"example.com": true, "EXAMPLE.com": true, "example.com.": true, "::1": true, "a.example.org": true, "a.b.example.org": true,
		"example.org": false, "a.example.com": false, "notexample.com": false, "evilexample.org": false, ".example.org": false, "": false,
	} {
		if l.allows(host) != want {
			t.Errorf("allows(%q) = %v", host, !want)
		}
	}
}

func TestProxy(t *testing.T) {
	t.Parallel()
	page := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "hello "+r.Host) })
	plain, secure := httptest.NewServer(page), httptest.NewTLSServer(page)
	defer plain.Close()
	defer secure.Close()

	p, err := startProxy(hostList{"127.0.0.1"}, upstream{direct: true})
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	via, _ := url.Parse(p.url())
	tr := secure.Client().Transport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyURL(via)
	cl := &http.Client{Transport: tr}

	get := func(u string) (int, string, error) {
		r, err := cl.Get(u)
		if err != nil {
			return 0, "", err
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(b), nil
	}
	for _, u := range []string{plain.URL, secure.URL} {
		if code, body, err := get(u); err != nil || code != 200 || !strings.HasPrefix(body, "hello 127.0.0.1") {
			t.Errorf("%s = %d %q %v", u, code, body, err)
		}
	}
	local := func(u string) string { return strings.Replace(u, "127.0.0.1", "localhost", 1) }
	if code, body, _ := get(local(plain.URL)); code != 403 || !strings.Contains(body, "localhost is not in allowed_hosts") {
		t.Errorf("refused http = %d %q", code, body)
	}
	if _, _, err := get(local(secure.URL)); err == nil {
		t.Error("CONNECT to a refused host went through")
	}
	if got := p.takeRefused(); len(got) != 1 || got[0] != "localhost" {
		t.Errorf("refused = %v", got)
	}

	// A Host header that names another site does not choose where it goes.
	c, err := net.Dial("tcp", via.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "GET %s/ HTTP/1.1\r\nHost: evil.test\r\nConnection: close\r\n\r\n", plain.URL)
	if b, _ := io.ReadAll(c); !strings.Contains(string(b), "hello 127.0.0.1") {
		t.Errorf("Host mismatch = %q", b)
	}
}

func TestServeWire(t *testing.T) {
	t.Parallel()
	in := strings.NewReader(`{"id":1,"method":"initialize","params":{}}
{"id":2,"method":"call","params":{"declaration":{"name":"C"},"operation":"snapshot"}}
`)
	var out strings.Builder
	serve(in, &out, newSessions())
	for _, want := range []string{`"id":"mhl.browser.playwright"`, "C: allowed_hosts is required"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}
