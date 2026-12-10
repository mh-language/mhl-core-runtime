package cron

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// LaunchdLabel is the dispatcher's launchd label.
const LaunchdLabel = "io.github.mh-language.mhl.cron"

// Launchd is a per-user launchd agent. Unlike cron, it runs in the user's
// login session — where command-line agents find the login keychain.
type Launchd struct {
	// AgentsDir is ~/Library/LaunchAgents.
	AgentsDir string
	// UID names the gui/<uid> domain the agent is loaded into.
	UID int
	// Bin is the launchctl command; empty means "launchctl" on PATH.
	Bin string
}

// Name implements Backend.
func (Launchd) Name() string { return "launchd" }

func (l Launchd) bin() string {
	if l.Bin != "" {
		return l.Bin
	}
	return "launchctl"
}

func (l Launchd) plistPath() string {
	return filepath.Join(l.AgentsDir, LaunchdLabel+".plist")
}

// LaunchdPlist is the agent's property list: `mhl cron tick` every 60
// seconds and at login (to catch up), its children left running when the
// tick exits (AbandonProcessGroup), output appended to e.Log.
func LaunchdPlist(e Entry) string {
	esc := func(s string) string {
		var b strings.Builder
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + LaunchdLabel + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + esc(e.Exe) + `</string>
		<string>cron</string>
		<string>tick</string>
	</array>
	<key>StartInterval</key>
	<integer>60</integer>
	<key>RunAtLoad</key>
	<true/>
	<key>AbandonProcessGroup</key>
	<true/>
	<key>StandardOutPath</key>
	<string>` + esc(e.Log) + `</string>
	<key>StandardErrorPath</key>
	<string>` + esc(e.Log) + `</string>
</dict>
</plist>
`
}

// Show implements Backend.
func (l Launchd) Show(e Entry) string {
	return "# " + l.plistPath() + "\n" + LaunchdPlist(e) +
		"# then: launchctl bootstrap gui/" + strconv.Itoa(l.UID) + " " + l.plistPath()
}

func (l Launchd) launchctl(args ...string) error {
	var out bytes.Buffer
	cmd := exec.Command(l.bin(), args...)
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("launchctl %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(out.String()))
	}
	return nil
}

func (l Launchd) domain() string  { return "gui/" + strconv.Itoa(l.UID) }
func (l Launchd) service() string { return l.domain() + "/" + LaunchdLabel }

// Install implements Backend: it writes the plist and (re)loads the agent.
func (l Launchd) Install(e Entry) error {
	if err := os.MkdirAll(l.AgentsDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(l.plistPath(), []byte(LaunchdPlist(e)), 0o644); err != nil {
		return err
	}
	_ = l.launchctl("bootout", l.service()) // not loaded yet is fine
	return l.launchctl("bootstrap", l.domain(), l.plistPath())
}

// Uninstall implements Backend: it unloads the agent and deletes the plist.
func (l Launchd) Uninstall() error {
	_ = l.launchctl("bootout", l.service()) // not loaded is fine
	if err := os.Remove(l.plistPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Installed implements Backend.
func (l Launchd) Installed() (bool, error) {
	_, err := os.Stat(l.plistPath())
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
