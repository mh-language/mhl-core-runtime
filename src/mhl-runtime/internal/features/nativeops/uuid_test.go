package nativeops_test

import (
	"regexp"
	"testing"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/features/nativeops"
)

var canonicalUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func TestUUIDv4Shape(t *testing.T) {
	got, err := nativeops.UUIDv4()
	if err != nil {
		t.Fatalf("UUIDv4: %v", err)
	}
	if !canonicalUUID.MatchString(got) {
		t.Fatalf("UUIDv4() = %q, not canonical form", got)
	}
	if got[14] != '4' {
		t.Errorf("UUIDv4() version nibble = %c, want 4 (%q)", got[14], got)
	}
	if v := got[19]; v != '8' && v != '9' && v != 'a' && v != 'b' {
		t.Errorf("UUIDv4() variant nibble = %c, want 8/9/a/b (%q)", v, got)
	}
}

func TestUUIDv7Shape(t *testing.T) {
	got, err := nativeops.UUIDv7()
	if err != nil {
		t.Fatalf("UUIDv7: %v", err)
	}
	if !canonicalUUID.MatchString(got) {
		t.Fatalf("UUIDv7() = %q, not canonical form", got)
	}
	if got[14] != '7' {
		t.Errorf("UUIDv7() version nibble = %c, want 7 (%q)", got[14], got)
	}
	if v := got[19]; v != '8' && v != '9' && v != 'a' && v != 'b' {
		t.Errorf("UUIDv7() variant nibble = %c, want 8/9/a/b (%q)", v, got)
	}
}

func TestUUIDsAreUnique(t *testing.T) {
	seen := make(map[string]bool, 2000)
	for i := 0; i < 1000; i++ {
		for _, gen := range []func() (string, error){nativeops.UUIDv4, nativeops.UUIDv7} {
			id, err := gen()
			if err != nil {
				t.Fatalf("generate: %v", err)
			}
			if seen[id] {
				t.Fatalf("duplicate UUID %q after %d iterations", id, i)
			}
			seen[id] = true
		}
	}
}

// TestUUIDv7IsTimeOrdered checks that v7 values minted across a millisecond
// boundary sort lexicographically in creation order — the property that
// motivates v7 over v4 for database keys.
func TestUUIDv7IsTimeOrdered(t *testing.T) {
	first, err := nativeops.UUIDv7()
	if err != nil {
		t.Fatalf("UUIDv7: %v", err)
	}
	time.Sleep(2 * time.Millisecond)
	second, err := nativeops.UUIDv7()
	if err != nil {
		t.Fatalf("UUIDv7: %v", err)
	}
	if first >= second {
		t.Errorf("expected %q < %q (time-ordered)", first, second)
	}
}

func TestUUIDIsValid(t *testing.T) {
	cases := []struct {
		name    string
		s       string
		version int
		want    bool
	}{
		{"lowercase v4", "9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d", 0, true},
		{"uppercase", "6BA7B810-9DAD-11D1-80B4-00C04FD430C8", 0, true},
		{"mixed case", "6ba7B810-9dad-11D1-80b4-00c04FD430c8", 0, true},
		{"nil uuid", "00000000-0000-0000-0000-000000000000", 0, true},
		{"max uuid", "ffffffff-ffff-ffff-ffff-ffffffffffff", 0, true},
		{"non-RFC variant, any version", "9b1deb4d-3b7d-4bad-cbdd-2b0d7b3dcb6d", 0, true},
		{"empty", "", 0, false},
		{"not a uuid", "nao-e-uuid", 0, false},
		{"unhyphenated", "9b1deb4d3b7d4bad9bdd2b0d7b3dcb6d", 0, false},
		{"braces", "{9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d}", 0, false},
		{"urn prefix", "urn:uuid:9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d", 0, false},
		{"non-hex digit", "9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6g", 0, false},
		{"hyphen misplaced", "9b1deb4-d3b7d-4bad-9bdd-2b0d7b3dcb6d", 0, false},
		{"trailing space", "9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d ", 0, false},
		{"too short", "9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6", 0, false},
		{"v4 as v4", "9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d", 4, true},
		{"v4 as v7", "9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d", 7, false},
		{"v1 uppercase as v1", "6BA7B810-9DAD-11D1-80B4-00C04FD430C8", 1, true},
		{"v7 as v7", "018f3c4e-7a2b-7c3d-a4e5-f60718293a4b", 7, true},
		{"v4 wrong variant", "9b1deb4d-3b7d-4bad-cbdd-2b0d7b3dcb6d", 4, false},
		{"v4 variant uppercase B", "9B1DEB4D-3B7D-4BAD-BBDD-2B0D7B3DCB6D", 4, true},
		{"nil uuid has no version", "00000000-0000-0000-0000-000000000000", 4, false},
		{"version out of range", "9b1deb4d-3b7d-4bad-9bdd-2b0d7b3dcb6d", 9, false},
	}
	for _, c := range cases {
		if got := nativeops.UUIDIsValid(c.s, c.version); got != c.want {
			t.Errorf("%s: UUIDIsValid(%q, %d) = %v, want %v", c.name, c.s, c.version, got, c.want)
		}
	}
}

// TestUUIDIsValidAcceptsGenerated checks the validator against the
// generators, version included.
func TestUUIDIsValidAcceptsGenerated(t *testing.T) {
	for _, g := range []struct {
		version int
		gen     func() (string, error)
	}{{4, nativeops.UUIDv4}, {7, nativeops.UUIDv7}} {
		for i := 0; i < 100; i++ {
			id, err := g.gen()
			if err != nil {
				t.Fatalf("v%d: %v", g.version, err)
			}
			if !nativeops.UUIDIsValid(id, 0) || !nativeops.UUIDIsValid(id, g.version) {
				t.Fatalf("UUIDIsValid rejects generated v%d %q", g.version, id)
			}
		}
	}
}
