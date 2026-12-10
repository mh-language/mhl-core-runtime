//go:build unix

package cron

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.lock")
	if Held(path) {
		t.Fatal("Held before anyone locked")
	}
	l, err := TryLock(path)
	if err != nil {
		t.Fatal(err)
	}
	// flock locks belong to an open file description: a second open of the
	// same file conflicts, as another process would.
	if _, err := TryLock(path); !errors.Is(err, ErrLocked) {
		t.Errorf("second TryLock = %v, want ErrLocked", err)
	}
	if !Held(path) {
		t.Error("Held = false while locked")
	}
	if err := l.Unlock(); err != nil {
		t.Fatal(err)
	}
	if Held(path) {
		t.Error("Held after Unlock")
	}
	l2, err := TryLock(path)
	if err != nil {
		t.Fatalf("TryLock after Unlock: %v", err)
	}
	l2.Unlock()
}

// fakeCrontab writes a `crontab` stand-in keeping the table in a file:
// `-l` prints it (or "no crontab for user" when absent), `-` replaces it.
func fakeCrontab(t *testing.T) (Crontab, string) {
	t.Helper()
	dir := t.TempDir()
	table := filepath.Join(dir, "table")
	script := `#!/bin/sh
case "$1" in
-l) if [ -f "` + table + `" ]; then cat "` + table + `"; else echo "no crontab for tester" >&2; exit 1; fi ;;
-) cat > "` + table + `" ;;
*) echo "bad args: $*" >&2; exit 2 ;;
esac
`
	bin := filepath.Join(dir, "crontab")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return Crontab{Bin: bin}, table
}

func TestCrontabInstallKeepsTheUsersLines(t *testing.T) {
	c, table := fakeCrontab(t)
	e := Entry{Exe: "/opt/my tools/mhl", Log: "/home/me/.mhl/cron/tick.log"}

	// No crontab yet.
	if ok, err := c.Installed(); err != nil || ok {
		t.Fatalf("Installed on an empty crontab = %v, %v", ok, err)
	}
	if err := c.Uninstall(); err != nil {
		t.Fatalf("Uninstall with nothing installed: %v", err)
	}
	if err := c.Install(e); err != nil {
		t.Fatal(err)
	}
	want := "* * * * * '/opt/my tools/mhl' cron tick >>'/home/me/.mhl/cron/tick.log' 2>&1  # mhl-cron\n"
	if b, _ := os.ReadFile(table); string(b) != want {
		t.Errorf("table = %q, want %q", b, want)
	}

	// The user's own lines survive an update and a removal.
	user := "MAILTO=me\n0 3 * * * backup.sh\n"
	if err := os.WriteFile(table, []byte(user+CrontabLine(Entry{Exe: "/old/mhl", Log: e.Log})+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.Install(e); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(table)
	if string(b) != user+want {
		t.Errorf("after reinstall: %q, want %q", b, user+want)
	}
	if strings.Count(string(b), CrontabMarker) != 1 {
		t.Errorf("more than one mhl line: %q", b)
	}
	if ok, _ := c.Installed(); !ok {
		t.Error("Installed = false after Install")
	}
	if err := c.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(table); string(b) != user {
		t.Errorf("after Uninstall: %q, want %q", b, user)
	}
}

func TestCrontabQuoting(t *testing.T) {
	got := CrontabLine(Entry{Exe: "/it's/100%/mhl", Log: "/l"})
	want := `* * * * * '/it'\''s/100\%/mhl' cron tick >>'/l' 2>&1  # mhl-cron`
	if got != want {
		t.Errorf("CrontabLine = %s, want %s", got, want)
	}
}

func TestCrontabMissing(t *testing.T) {
	c := Crontab{Bin: filepath.Join(t.TempDir(), "no-such-crontab")}
	if err := c.Install(Entry{Exe: "/x", Log: "/y"}); err == nil || !strings.Contains(err.Error(), "--no-install") {
		t.Errorf("Install without crontab = %v, want a hint at --no-install", err)
	}
}

func TestLaunchdInstall(t *testing.T) {
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	bin := filepath.Join(dir, "launchctl")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$*\" >> \""+calls+"\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	l := Launchd{AgentsDir: filepath.Join(dir, "LaunchAgents"), UID: 501, Bin: bin}
	e := Entry{Exe: "/opt/homebrew/bin/mhl", Log: "/Users/me/.mhl/cron/tick.log"}
	if err := l.Install(e); err != nil {
		t.Fatal(err)
	}
	plist, err := os.ReadFile(filepath.Join(l.AgentsDir, LaunchdLabel+".plist"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<string>/opt/homebrew/bin/mhl</string>", "<string>tick</string>", "<key>StartInterval</key>\n\t<integer>60</integer>", "<key>AbandonProcessGroup</key>\n\t<true/>", "<string>/Users/me/.mhl/cron/tick.log</string>"} {
		if !strings.Contains(string(plist), want) {
			t.Errorf("plist missing %q:\n%s", want, plist)
		}
	}
	if ok, _ := l.Installed(); !ok {
		t.Error("Installed = false after Install")
	}
	if err := l.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if ok, _ := l.Installed(); ok {
		t.Error("Installed = true after Uninstall")
	}
	got, _ := os.ReadFile(calls)
	want := "bootout gui/501/" + LaunchdLabel + "\nbootstrap gui/501 " + filepath.Join(l.AgentsDir, LaunchdLabel+".plist") + "\nbootout gui/501/" + LaunchdLabel + "\n"
	if string(got) != want {
		t.Errorf("launchctl calls:\n%s\nwant:\n%s", got, want)
	}
}

func TestLaunchdPlistEscapes(t *testing.T) {
	p := LaunchdPlist(Entry{Exe: "/a&b/<mhl>", Log: "/l"})
	if !strings.Contains(p, "<string>/a&amp;b/&lt;mhl&gt;</string>") {
		t.Errorf("plist does not escape the path:\n%s", p)
	}
}
