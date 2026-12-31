package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func fastLogin(t *testing.T) {
	poll, grace := loginPoll, signInGrace
	loginPoll, signInGrace = 10*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { loginPoll, signInGrace = poll, grace })
}

func loginProps(t *testing.T) (props, string) {
	path := filepath.Join(t.TempDir(), "auth", "app.json")
	return props{
		"allowed_hosts": []string{"*.example.com"},
		"storage_state": path,
		"login_pages":   []string{"login.example.com", "app.example.com/signin"},
	}, path
}

const home = "https://app.example.com/home"

func TestLoginSavesAndOpenUsesIt(t *testing.T) {
	fastLogin(t)
	all := newTestSessions(t)
	over, path := loginProps(t)
	_, err := do(t, all, over, "open", home)
	wantErr(t, err, "no saved login")

	if got := must(t, all, over, "login", "https://login.example.com/signs-in", home); got != path {
		t.Fatalf("login = %v", got)
	}
	info, err := os.Stat(path)
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("saved login: %v %v", info, err)
	}
	if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 1 {
		t.Fatalf("files left: %v", left)
	}
	must(t, all, over, "open", home)
	if got := must(t, all, over, "snapshot").(string); !strings.Contains(got, "--storage-state "+path) || !strings.Contains(got, "--headless") {
		t.Fatalf("the browser was started with %q", got)
	}
}

func TestLoginFailures(t *testing.T) {
	fastLogin(t)
	all := newTestSessions(t)
	over, path := loginProps(t)
	_, err := do(t, all, over, "login", "https://login.example.com/closes", home)
	wantErr(t, err, "the window was closed")
	_, err = do(t, all, over, "login", "https://login.example.com/stays?state=SECRET", home, "300ms")
	wantErr(t, err, "stopped at login.example.com")
	wantErr(t, err, "timed out after 300ms")
	if strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("the error shows the address's query: %v", err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("a failed login was saved")
	}
	_, err = do(t, all, nil, "login", "https://example.com", "https://example.com")
	wantErr(t, err, "login needs storage_state")
	_, err = do(t, all, over, "login", home, "https://evil.test/")
	wantErr(t, err, "evil.test is not in allowed_hosts")
	_, err = do(t, all, over, "login", home)
	wantErr(t, err, "until must be a string")
}

func TestSavedLoginMustBePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no permission bits")
	}
	over, path := loginProps(t)
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	_ = os.WriteFile(path, []byte("{}"), 0o644)
	_, err := do(t, newTestSessions(t), over, "open", home)
	wantErr(t, err, "chmod 600")
}

func TestLoginPages(t *testing.T) {
	fastLogin(t)
	all := newTestSessions(t)
	over, _ := loginProps(t)
	delete(over, "storage_state")

	// An SSO with a valid login only passes through.
	if got := must(t, all, over, "open", "https://login.example.com/bounce").(string); !strings.Contains(got, "app.example.com/back") {
		t.Fatalf("open = %q", got)
	}
	must(t, all, over, "close")

	_, err := do(t, all, over, "open", "https://app.example.com/signin/step")
	wantErr(t, err, "login expired")
	// Nothing reaches the login page, not even a selector a model makes up.
	for _, op := range [][]any{{"snapshot"}, {"type", "#password", "x"}, {"screenshot", "x.png"}} {
		_, err = do(t, all, over, op[0].(string), op[1:]...)
		wantErr(t, err, "login expired")
	}
	must(t, all, over, "open", "https://app.example.com/signing-room") // not under /signin
	must(t, all, over, "snapshot")
}
