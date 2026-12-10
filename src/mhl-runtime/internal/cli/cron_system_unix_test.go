//go:build unix

package cli_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestCronSystem installs the real dispatcher — the user's crontab line on
// Linux, the launchd agent on macOS — schedules a job every minute, waits
// for the system to fire it, then removes both. Local only (`make
// cron-test`): CI cannot touch a real scheduler. It uses the real
// ~/.mhl/cron, because the system starts the tick with the user's own HOME,
// and skips when mhl cron is already in use on this machine.
func TestCronSystem(t *testing.T) {
	if os.Getenv("MHL_TEST_CRON") != "1" {
		t.Skip("set MHL_TEST_CRON=1 (make cron-test) to install the real scheduler")
	}
	bin := os.Getenv("MHL_TEST_CRON_BIN")
	if bin == "" {
		t.Fatal("MHL_TEST_CRON_BIN must name a built mhl binary")
	}
	mhl := func(dir string, args ...string) (string, error) {
		cmd := exec.Command(bin, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	out, err := mhl(".", "cron", "list", "--format", "json")
	if err != nil {
		t.Fatalf("cron list: %v\n%s", err, out)
	}
	var before struct {
		Jobs      []json.RawMessage `json:"jobs"`
		Scheduler struct {
			Installed bool `json:"installed"`
		} `json:"scheduler"`
	}
	if err := json.Unmarshal([]byte(out), &before); err != nil {
		t.Fatalf("cron list --format json: %v\n%s", err, out)
	}
	if len(before.Jobs) > 0 || before.Scheduler.Installed {
		t.Skip("mhl cron is in use on this machine (jobs or the scheduler are installed): not touching it")
	}

	project := t.TempDir()
	program := "workflow Fire {\n    step Mark {\n        fs.write(\"fired.txt\", \"fired\")\n    }\n}\n"
	if err := os.WriteFile(filepath.Join(project, "main.mh"), []byte(program), 0o644); err != nil {
		t.Fatal(err)
	}
	const id = "mhl-system-test"
	if out, err := mhl(project, "cron", "add", "* * * * *", "main.mh", "--name", id); err != nil {
		t.Fatalf("cron add: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		if out, err := mhl(".", "cron", "remove", id); err != nil {
			t.Errorf("cron remove: %v\n%s\nremove the scheduler by hand if it stayed", err, out)
		}
	})

	deadline := time.Now().Add(150 * time.Second)
	for {
		if b, err := os.ReadFile(filepath.Join(project, "fired.txt")); err == nil && string(b) == "fired" {
			break
		}
		if time.Now().After(deadline) {
			logs, _ := mhl(".", "cron", "logs", id)
			list, _ := mhl(".", "cron", "list")
			t.Fatalf("the system did not fire the job within 150s\n%s\n%s", list, logs)
		}
		time.Sleep(2 * time.Second)
	}
	// The run file is complete once the lock is released; give it a moment.
	for range 10 {
		if out, _ := mhl(".", "cron", "list"); strings.Contains(out, " ok ") {
			return
		}
		time.Sleep(time.Second)
	}
	out, _ = mhl(".", "cron", "list")
	t.Errorf("the job fired but list does not report it ok:\n%s", out)
}
