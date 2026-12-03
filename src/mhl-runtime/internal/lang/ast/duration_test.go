package ast_test

import (
	"math"
	"testing"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

func TestParseDuration(t *testing.T) {
	valid := map[string]time.Duration{
		"250ms": 250 * time.Millisecond,
		"30s":   30 * time.Second,
		"5m":    5 * time.Minute,
		"2h":    2 * time.Hour,
		"7d":    7 * 24 * time.Hour,
		"1.5s":  1500 * time.Millisecond,
		"1.5m":  90 * time.Second,
		"-1h":   -time.Hour,
		"+2s":   2 * time.Second,
		"0s":    0,
		// The largest whole numbers of each unit an int64 of nanoseconds holds.
		"106751d":     106751 * 24 * time.Hour,
		"9223372036s": 9223372036 * time.Second,
		"-106751d":    -106751 * 24 * time.Hour,
	}
	for s, want := range valid {
		if got, ok := ast.ParseDuration(s); !ok || got != want {
			t.Errorf("ParseDuration(%q) = %v, %v; want %v", s, got, ok, want)
		}
	}

	for _, s := range []string{
		"", "s", "5", "ms", "5 s", " 5s", "5S", "5sec", "5days",
		// What strconv.ParseFloat takes but the notation does not.
		"Infs", "+Infs", "-Infs", "NaNs", "1e2s", "1E2s", "0x10s", "0x1p4s", ".5s", "5.s", "1_000s",
		// Past what time.Duration holds (about 292 years either way): this
		// used to convert to a CPU-dependent value instead of failing.
		"106752d", "9223372037s", "99999999999d", "-106752d", "9999999999999999999999ms",
	} {
		if got, ok := ast.ParseDuration(s); ok {
			t.Errorf("ParseDuration(%q) = %v, want not ok", s, got)
		}
	}
}

func TestDurationFromSeconds(t *testing.T) {
	for n, want := range map[float64]time.Duration{
		1.5:        1500 * time.Millisecond,
		0:          0,
		-1:         -time.Second,
		9223372036: 9223372036 * time.Second,
	} {
		if got, ok := ast.DurationFromSeconds(n); !ok || got != want {
			t.Errorf("DurationFromSeconds(%v) = %v, %v; want %v", n, got, ok, want)
		}
	}
	for _, n := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 1e300, -1e300, 9223372037} {
		if got, ok := ast.DurationFromSeconds(n); ok {
			t.Errorf("DurationFromSeconds(%v) = %v, want not ok", n, got)
		}
	}
}
