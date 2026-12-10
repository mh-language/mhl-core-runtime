package cron

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"strings"
)

// CrontabMarker ends the one line of the user's crontab mhl owns. Install
// and Uninstall touch that line only.
const CrontabMarker = "# mhl-cron"

// Crontab is the user's crontab, edited through the `crontab` command.
type Crontab struct {
	// Bin is the crontab command; empty means "crontab" on PATH.
	Bin string
}

// Name implements Backend.
func (Crontab) Name() string { return "crontab" }

func (c Crontab) bin() string {
	if c.Bin != "" {
		return c.Bin
	}
	return "crontab"
}

// CrontabLine is the dispatcher's crontab line for e.
func CrontabLine(e Entry) string {
	return "* * * * * " + crontabQuote(e.Exe) + " cron tick >>" + crontabQuote(e.Log) + " 2>&1  " + CrontabMarker
}

// crontabQuote single-quotes s for the shell cron hands the line to, and
// escapes %, which cron itself turns into a newline even inside quotes.
func crontabQuote(s string) string {
	q := "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	return strings.ReplaceAll(q, "%", `\%`)
}

// Show implements Backend.
func (Crontab) Show(e Entry) string { return CrontabLine(e) }

func (c Crontab) read() ([]string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(c.bin(), "-l")
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("no crontab command found: install cron, or pass --no-install and run `mhl cron tick` every minute yourself")
		}
		if strings.Contains(strings.ToLower(stderr.String()), "no crontab") {
			return nil, nil
		}
		return nil, fmt.Errorf("crontab -l: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	text := strings.TrimRight(stdout.String(), "\n")
	if text == "" {
		return nil, nil
	}
	return strings.Split(text, "\n"), nil
}

func (c Crontab) write(lines []string) error {
	content := strings.Join(lines, "\n")
	if content != "" {
		content += "\n"
	}
	var stderr bytes.Buffer
	cmd := exec.Command(c.bin(), "-")
	cmd.Stdin, cmd.Stderr = strings.NewReader(content), &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("crontab -: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// splitMarked separates mhl's lines from the user's.
func splitMarked(lines []string) (others, ours []string) {
	for _, l := range lines {
		if strings.HasSuffix(strings.TrimSpace(l), CrontabMarker) {
			ours = append(ours, l)
		} else {
			others = append(others, l)
		}
	}
	return others, ours
}

// Install implements Backend: every other line is kept as it was.
func (c Crontab) Install(e Entry) error {
	lines, err := c.read()
	if err != nil {
		return err
	}
	others, ours := splitMarked(lines)
	line := CrontabLine(e)
	if len(ours) == 1 && ours[0] == line {
		return nil
	}
	return c.write(append(others, line))
}

// Uninstall implements Backend.
func (c Crontab) Uninstall() error {
	lines, err := c.read()
	if err != nil {
		return err
	}
	others, ours := splitMarked(lines)
	if len(ours) == 0 {
		return nil
	}
	return c.write(others)
}

// Installed implements Backend.
func (c Crontab) Installed() (bool, error) {
	lines, err := c.read()
	if err != nil {
		return false, err
	}
	_, ours := splitMarked(lines)
	return len(ours) > 0, nil
}
