package nativeops_test

import (
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/features/nativeops"
)

func TestTimeFormatInZone(t *testing.T) {
	// The host's TZ must not leak into a named zone's result.
	t.Setenv("TZ", "Asia/Tokyo")

	cases := []struct {
		value, layout, zone, want string
	}{
		{"2026-12-03T13:00:00Z", "HH:mm", "America/Sao_Paulo", "10:00"},
		{"2026-12-03T13:00:00Z", "HH:mm", "America/New_York", "08:00"},
		// Daylight saving: New York is UTC-4 in July.
		{"2026-07-03T13:00:00Z", "HH:mm", "America/New_York", "09:00"},
		// The local date can differ from the UTC one.
		{"2026-12-04T01:30:00Z", "yyyy-MM-dd", "America/Sao_Paulo", "2026-12-03"},
		// Empty layout = RFC3339 with the zone's offset.
		{"2026-12-03T13:00:00Z", "", "America/Sao_Paulo", "2026-12-03T10:00:00-03:00"},
		// An input with its own offset is the same instant.
		{"2026-12-03T10:00:00-03:00", "HH:mm", "UTC", "13:00"},
		// Go's zone tokens survive the friendly-token scan.
		{"2026-12-03T13:00:00Z", "2006-01-02 15:04 MST", "America/New_York", "2026-12-03 08:00 EST"},
		{"2026-12-03T13:00:00Z", "HH:mm Z07:00", "America/Sao_Paulo", "10:00 -03:00"},
		// No zone: unchanged behaviour.
		{"2026-12-03T13:00:00Z", "HH:mm", "", "13:00"},
	}
	for _, c := range cases {
		got, err := nativeops.TimeFormatIn(c.value, c.layout, c.zone)
		if err != nil {
			t.Errorf("TimeFormatIn(%q, %q, %q): %v", c.value, c.layout, c.zone, err)
			continue
		}
		if got != c.want {
			t.Errorf("TimeFormatIn(%q, %q, %q) = %q, want %q", c.value, c.layout, c.zone, got, c.want)
		}
	}
}

func TestTimeParseInZone(t *testing.T) {
	t.Setenv("TZ", "Asia/Tokyo")

	cases := []struct {
		text, layout, zone, want string
	}{
		{"2026-12-03 08:00", "yyyy-MM-dd HH:mm", "America/Sao_Paulo", "2026-12-03T11:00:00Z"},
		{"2026-07-03 08:00", "yyyy-MM-dd HH:mm", "America/New_York", "2026-07-03T12:00:00Z"},
		// A text that carries an offset keeps it.
		{"2026-12-03T10:00:00-03:00", "", "Asia/Tokyo", "2026-12-03T13:00:00Z"},
		{"2026-12-03 08:00", "yyyy-MM-dd HH:mm", "", "2026-12-03T08:00:00Z"},
	}
	for _, c := range cases {
		got, err := nativeops.TimeParseIn(c.text, c.layout, c.zone)
		if err != nil {
			t.Errorf("TimeParseIn(%q, %q, %q): %v", c.text, c.layout, c.zone, err)
			continue
		}
		if got != c.want {
			t.Errorf("TimeParseIn(%q, %q, %q) = %q, want %q", c.text, c.layout, c.zone, got, c.want)
		}
	}
}

func TestTimeZoneUnknownNamesTheZone(t *testing.T) {
	for _, zone := range []string{"America/Nao_Existe", "Local", "../../etc/passwd"} {
		_, err := nativeops.TimeFormatIn("2026-12-03T13:00:00Z", "HH:mm", zone)
		if err == nil || !strings.Contains(err.Error(), zone) {
			t.Errorf("TimeFormatIn zone %q: err = %v, want an error naming the zone", zone, err)
		}
		_, err = nativeops.TimeParseIn("2026-12-03 08:00", "yyyy-MM-dd HH:mm", zone)
		if err == nil || !strings.Contains(err.Error(), zone) {
			t.Errorf("TimeParseIn zone %q: err = %v, want an error naming the zone", zone, err)
		}
	}
}
