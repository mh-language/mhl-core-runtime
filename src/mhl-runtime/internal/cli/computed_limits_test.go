//go:build !windows

package cli_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An agent's retry/cache/rate_limit limits and a wait's timeout may be
// computed — `env("RETRIES", "3")` — instead of a literal. These tests run
// each through `mhl run`, checking the value is applied, not just accepted.

func TestComputedRetryLimitsAreApplied(t *testing.T) {
	t.Setenv("MHL_TEST_RETRIES", "3")
	counter := filepath.Join(t.TempDir(), "attempts")
	_, err, _ := runTimeoutSource(t, `
agent Flaky {
    command: "sh"
    args: ["-c", "echo x >> '`+counter+`'; exit 1"]
    retry: {
        max_attempts: env("MHL_TEST_RETRIES")
        delay: env("MHL_TEST_RETRY_DELAY_UNSET", "10ms")
    }
}

pipeline P {
    step S { Flaky.run(prompt: "x") }
}
`)
	if err == nil {
		t.Fatal("want the run to fail after its retries")
	}
	if n := attempts(t, counter); n != 3 {
		t.Fatalf("ran %d attempts, want 3 (from MHL_TEST_RETRIES)", n)
	}
}

func TestComputedCacheTTLIsApplied(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "calls")
	out, err, _ := runTimeoutSource(t, `
agent Counted {
    command: "sh"
    args: ["-c", "echo x >> '`+counter+`'; echo answer"]
    cache: { ttl: env("MHL_TEST_CACHE_TTL_UNSET", "1h") }
}

pipeline P {
    step S {
        log(Counted.run(prompt: "same"))
        log(Counted.run(prompt: "same"))
    }
}
`)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if n := attempts(t, counter); n != 1 {
		t.Fatalf("agent ran %d times, want 1 (the second call is a cache hit)", n)
	}
}

// A computed rate_limit.concurrency is applied: each call holds a lock dir
// for a moment, so two calls in flight at once would fail one of them.
func TestComputedRateLimitIsApplied(t *testing.T) {
	t.Setenv("MHL_TEST_AGENT_CONCURRENCY", "1")
	lock := filepath.Join(t.TempDir(), "lock")
	out, err, _ := runTimeoutSource(t, `
agent Exclusive {
    command: "sh"
    args: ["-c", "mkdir '`+lock+`' || exit 1; sleep 0.1; rmdir '`+lock+`'; echo ok"]
    rate_limit: { concurrency: env("MHL_TEST_AGENT_CONCURRENCY") }
}

pipeline P {
    step S {
        spawn rs concurrency 3 = Exclusive.run(prompt: "call ${i}") for i in [1, 2, 3]
        wait rs
        log("all done")
    }
}
`)
	if err != nil || !strings.Contains(out, "all done") {
		t.Fatalf("calls overlapped despite rate_limit.concurrency 1: %v\n%s", err, out)
	}
}

// The limiter is shared by every call of the agent, so its computed fields
// are evaluated once, by the call that builds it.
func TestComputedRateLimitIsEvaluatedOnce(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "evaluations")
	out, err, _ := runTimeoutSource(t, `
tool Limits {
    concurrency() -> json.parse(cmd.exec(["sh", "-c", "echo x >> '`+counter+`'; echo 2"]).stdout)
}

agent Limited {
    command: "sh"
    args: ["-c", "echo ok"]
    rate_limit: { concurrency: Limits.concurrency() }
}

pipeline P {
    step S {
        Limited.run(prompt: "a")
        Limited.run(prompt: "b")
        Limited.run(prompt: "c")
        log("done")
    }
}
`)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if n := attempts(t, counter); n != 1 {
		t.Fatalf("rate_limit.concurrency evaluated %d times, want 1", n)
	}
}

func TestComputedWaitTimeoutIsApplied(t *testing.T) {
	t.Setenv("MHL_TEST_WAIT_TIMEOUT", "150ms")
	_, err, took := runTimeoutSource(t, `
agent Slow {
    command: "sh"
    args: ["-c", "sleep 3; echo late"]
}

pipeline P {
    step S {
        spawn r = Slow.run(prompt: "x")
        wait r timeout env("MHL_TEST_WAIT_TIMEOUT")
    }
}
`)
	if err == nil || !strings.Contains(err.Error(), "wait: timed out after 150ms") {
		t.Fatalf("want the wait to time out after 150ms, got %v", err)
	}
	if took > 2*time.Second {
		t.Fatalf("run took %v: the wait timeout was not applied", took)
	}
}

// A computed limit that is not a valid value fails the call, naming the
// field — it never quietly turns the limit off.
func TestComputedLimitsRejectInvalidValues(t *testing.T) {
	cases := []struct {
		name, decl, call, want string
	}{
		{"retry count not a number", `retry: { max_attempts: env("MHL_TEST_UNSET", "three") }`, `A.run(prompt: "x")`,
			`agent "A": retry.max_attempts must be a positive integer, got "three"`},
		{"retry count zero", `retry: { max_attempts: env("MHL_TEST_UNSET", "0") }`, `A.run(prompt: "x")`,
			`agent "A": retry.max_attempts must be a positive integer, got 0`},
		{"retry count fractional", `retry: { max_attempts: json.parse("2.5") }`, `A.run(prompt: "x")`,
			`agent "A": retry.max_attempts must be a positive integer, got 2.5`},
		{"retry delay negative", `retry: { delay: json.parse("-1") }`, `A.run(prompt: "x")`,
			`agent "A": retry.delay must be a non-negative duration, got -1s`},
		{"cache ttl zero", `cache: { ttl: env("MHL_TEST_UNSET", "0s") }`, `A.run(prompt: "x")`,
			`agent "A": cache.ttl must be a positive duration, got 0s`},
		{"cache ttl not a duration", `cache: { ttl: env("MHL_TEST_UNSET", "forever") }`, `A.run(prompt: "x")`,
			`agent "A": cache.ttl must be a duration (e.g. "30m"), got "forever"`},
		{"rate limit not a number", `rate_limit: { requests_per_minute: env("MHL_TEST_UNSET", "many") }`, `A.run(prompt: "x")`,
			`agent "A": rate_limit.requests_per_minute must be a positive integer, got "many"`},
		{"agent timeout past what a duration holds", `timeout: env("MHL_TEST_UNSET", "99999999999d")`, `A.run(prompt: "x")`,
			`agent "A": timeout must be a duration (e.g. "30m"), got "99999999999d"`},
		{"wait timeout zero", ``, `spawn r = A.run(prompt: "x")
        wait r timeout env("MHL_TEST_UNSET", "0s")`,
			`wait: timeout must be a positive duration, got 0s`},
		{"wait timeout literal string", ``, `spawn r = A.run(prompt: "x")
        wait r timeout "soon"`,
			`wait: timeout must be a duration (e.g. timeout 30s) or an expression`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := run(t, `
agent A {
    command: "sh"
    args: ["-c", "echo ok"]
    `+c.decl+`
}

pipeline P {
    step S {
        `+c.call+`
    }
}
`)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want an error containing %q, got %v", c.want, err)
			}
		})
	}
}
