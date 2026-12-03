//go:build !windows

package cli_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A cmd/http `timeout:` takes what an agent's `timeout:` takes — a duration
// literal, a duration string or a number of seconds — so it can come from
// the environment. Before, anything but a literal was silently dropped and
// the command ran with no limit at all.
func TestNativeTimeoutAcceptsComputedValues(t *testing.T) {
	t.Setenv("MHL_TEST_NATIVE_TIMEOUT", "100ms")
	cases := map[string]string{
		"literal":         `100ms`,
		"duration string": `"100ms"`,
		"seconds":         `0.1`,
		"env":             `env("MHL_TEST_NATIVE_TIMEOUT")`,
		"env default":     `env("MHL_TEST_NATIVE_TIMEOUT_UNSET", "100ms")`,
	}
	for name, timeout := range cases {
		t.Run(name, func(t *testing.T) {
			_, err, took := runTimeoutSource(t, wrapStep(`
        cmd.exec(["sh", "-c", "sleep 3; echo finished"], timeout: `+timeout+`)`))
			if err == nil || !strings.Contains(err.Error(), "deadline exceeded") {
				t.Fatalf("want the command stopped at its deadline, got err=%v", err)
			}
			if took > 2*time.Second {
				t.Fatalf("run took %v: the timeout was not applied", took)
			}
		})
	}
}

func TestNativeTimeoutExecAllAcceptsDurationString(t *testing.T) {
	_, err, took := runTimeoutSource(t, wrapStep(`
        cmd.exec_all([["sh", "-c", "sleep 3"]], timeout: "100ms")`))
	if err == nil || !strings.Contains(err.Error(), "deadline exceeded") {
		t.Fatalf("want the command stopped at its deadline, got err=%v", err)
	}
	if took > 2*time.Second {
		t.Fatalf("run took %v: the timeout was not applied", took)
	}
}

func TestNativeTimeoutHTTPAcceptsDurationString(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer srv.Close()
	_, err, took := runTimeoutSource(t, wrapStep(`
        http.get(url: "`+srv.URL+`", timeout: env("MHL_TEST_HTTP_TIMEOUT_UNSET", "100ms"))`))
	if err == nil {
		t.Fatal("want the request to fail at its deadline")
	}
	if took > 2*time.Second {
		t.Fatalf("run took %v: the timeout was not applied", took)
	}
}

// A value that is not a duration fails the call instead of running it with
// no limit.
func TestNativeTimeoutRejectsNonDuration(t *testing.T) {
	cases := []struct {
		call, want string
	}{
		{`cmd.exec(["true"], timeout: "soon")`, `cmd.exec: timeout must be a duration (e.g. "30m"), got "soon"`},
		{`cmd.exec(["true"], timeout: null)`, `cmd.exec: timeout must be a duration`},
		{`cmd.exec(["true"], timeout: -1)`, `cmd.exec: timeout must not be negative`},
		{`cmd.exec_all([["true"]], timeout: true)`, `cmd.exec_all: timeout must be a duration`},
		{`http.get(url: "http://127.0.0.1:1", timeout: "soon")`, `http: timeout must be a duration`},
		// Past what a duration holds: no longer converted to a CPU-dependent
		// value (about 292 years on arm64 — no limit — negative on amd64).
		{`cmd.exec(["true"], timeout: "Infs")`, `cmd.exec: timeout must be a duration (e.g. "30m"), got "Infs"`},
		{`cmd.exec(["true"], timeout: "99999999999d")`, `cmd.exec: timeout must be a duration (e.g. "30m"), got "99999999999d"`},
		{`cmd.exec(["true"], timeout: json.parse("1e300"))`, `cmd.exec: timeout must be a duration, got 1e+300 seconds, which no duration can hold`},
		{`time.sleep("1e2s")`, `time.sleep requires a duration`},
	}
	for _, c := range cases {
		t.Run(c.call, func(t *testing.T) {
			_, err := run(t, wrapStep(c.call))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want error containing %q, got %v", c.want, err)
			}
		})
	}
}

// time.add / time.sleep read their duration argument by the same rule.
func TestNativeTimeDurationArgumentsAcceptStrings(t *testing.T) {
	out, err := run(t, wrapStep(`
        log(time.add("2024-01-15T10:30:00Z", "1h"))
        log(time.add("2024-01-15T10:30:00Z", -3600))
        time.sleep("10ms")
        log("slept")`))
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	for _, want := range []string{"2024-01-15T11:30:00Z\n", "2024-01-15T09:30:00Z\n", "slept\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("output %q missing %q", out, want)
		}
	}
}
