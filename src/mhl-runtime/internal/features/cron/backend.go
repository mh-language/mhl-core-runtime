package cron

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
)

// ErrUnsupported is returned where mhl cron has no scheduler to install.
var ErrUnsupported = errors.New("mhl cron is not supported on this operating system yet (Linux and macOS are)")

// Entry is the one thing the operating system schedules: `<Exe> cron tick`
// every minute, its output appended to Log.
type Entry struct {
	Exe string
	Log string
}

// Backend installs and removes the dispatcher's entry in the operating
// system's scheduler. It never touches anything else there.
type Backend interface {
	// Name is how list and add name it: "crontab", "launchd".
	Name() string
	// Install puts e in place, replacing an earlier mhl entry.
	Install(e Entry) error
	// Uninstall removes the entry; nothing to remove is not an error.
	Uninstall() error
	// Installed reports whether the entry is in place.
	Installed() (bool, error)
	// Show is what Install writes, for someone installing it by hand
	// (`mhl cron add --no-install`).
	Show(e Entry) string
}

// SystemBackend is the scheduler of this machine: a launchd agent on macOS,
// the user's crontab on other Unix systems.
func SystemBackend() (Backend, error) {
	switch goruntime.GOOS {
	case "windows", "plan9", "js", "wasip1":
		return nil, ErrUnsupported
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("locating the home directory: %w", err)
		}
		return Launchd{AgentsDir: filepath.Join(home, "Library", "LaunchAgents"), UID: os.Getuid()}, nil
	default:
		return Crontab{}, nil
	}
}
