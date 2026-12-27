package nativeops

import (
	"fmt"
	"time"

	// Embed the IANA time zone database so a `zone:` argument resolves the
	// same way on every platform: Windows ships no zoneinfo, and a slim
	// container image often has none either. time.LoadLocation still prefers
	// the system's copy when there is one.
	_ "time/tzdata"
)

// LoadZone resolves name, an IANA time zone such as "America/Sao_Paulo" or
// "UTC", for a time.* op's `zone:` argument. "" and "Local" are refused: a
// zone is always named, so a run's result never depends on the host's TZ.
// The error names the zone the caller passed.
func LoadZone(name string) (*time.Location, error) {
	if name == "" || name == "Local" {
		return nil, fmt.Errorf("time zone %q: name an IANA zone such as \"America/Sao_Paulo\" or \"UTC\"", name)
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("unknown time zone %q", name)
	}
	return loc, nil
}

// TimeFormatIn is TimeFormat with the instant first converted to zone (an
// IANA name, see LoadZone) — the wall clock of that zone, daylight saving
// included. An empty layout renders RFC3339 with the zone's offset, e.g.
// "2026-12-03T10:00:00-03:00". zone "" is TimeFormat unchanged.
func TimeFormatIn(value, layout, zone string) (string, error) {
	if zone == "" {
		return TimeFormat(value, layout)
	}
	t, err := parseRFC3339(value)
	if err != nil {
		return "", fmt.Errorf("time.format %q: %w", value, err)
	}
	loc, err := LoadZone(zone)
	if err != nil {
		return "", fmt.Errorf("time.format: %w", err)
	}
	return t.In(loc).Format(friendlyLayoutToGo(layout)), nil
}

// TimeParseIn is TimeParse reading a text that carries no offset as a wall
// clock of zone (an IANA name, see LoadZone), so "2026-12-03 08:00" in
// "America/Sao_Paulo" is "2026-12-03T11:00:00Z". A text with its own offset
// keeps it. A wall clock skipped or repeated by a daylight-saving change
// resolves as Go's time.Date does. A calendar day with no layout is that
// zone's midnight. zone "" is TimeParse unchanged (UTC).
func TimeParseIn(text, layout, zone string) (string, error) {
	if zone == "" {
		return TimeParse(text, layout)
	}
	loc, err := LoadZone(zone)
	if err != nil {
		return "", fmt.Errorf("time.parse: %w", err)
	}
	t, err := parseWith(text, layout, loc)
	if err != nil {
		return "", fmt.Errorf("time.parse %q: %w", text, err)
	}
	return t.UTC().Format(time.RFC3339), nil
}
