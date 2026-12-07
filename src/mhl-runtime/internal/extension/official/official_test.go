package official

import (
	"regexp"
	"testing"
)

// TestListPinsReleasedArchives: every entry is an https archive of a
// packages-v* release with its sha256, the only source `mhl extension
// install <id>` should fetch unattended.
func TestListPinsReleasedArchives(t *testing.T) {
	want := regexp.MustCompile(`^https://github\.com/mh-language/mhl-core-runtime/releases/download/packages-v[0-9][^/]*/[a-z0-9-]+\.(tar\.gz|zip)#sha256=[0-9a-f]{64}$`)
	for _, id := range IDs() {
		source, _ := Source(id)
		if !want.MatchString(source) {
			t.Errorf("%s: %q is not a pinned packages-v* archive", id, source)
		}
	}
	if _, ok := Source("mhl.unknown"); ok {
		t.Error("Source answered an id the list does not have")
	}
}

// TestKindsNameListedPackages: every kind the list maps points at a package
// the list pins, so the install hint always names an installable id.
func TestKindsNameListedPackages(t *testing.T) {
	for _, kind := range []string{"mcp", "a2a"} {
		if _, ok := ForKind(kind); !ok {
			t.Errorf("no official package for kind %q", kind)
		}
	}
	for _, kind := range Kinds() {
		id, _ := ForKind(kind)
		if _, ok := Source(id); !ok {
			t.Errorf("kind %q maps to %q, which the list does not pin", kind, id)
		}
	}
}

// TestInstallHint: a declaration's `from` id decides the hint when it has one,
// its kind otherwise; a package the list does not have gets none.
func TestInstallHint(t *testing.T) {
	cases := []struct{ kind, provider, want string }{
		{"mcp", "", "install the official package with `mhl extension install mhl.mcp`"},
		{"state", "mhl.state.redis", "install the official package with `mhl extension install mhl.state.redis`"},
		{"data", "mhl.data.sqlite", "install the official package with `mhl extension install mhl.data.sqlite`"},
		{"mcp", "acme.mcp", ""}, // not official: the runtime cannot say where it comes from
		{"state", "", ""},       // three official packages serve it: the declaration names one
		{"zzz", "", ""},
	}
	for _, c := range cases {
		if got := InstallHint(c.kind, c.provider); got != c.want {
			t.Errorf("InstallHint(%q, %q) = %q, want %q", c.kind, c.provider, got, c.want)
		}
	}
}

// TestListIsOneRelease: every id points into the same packages-v* release,
// as `make official-list` writes it (tools/official-list lists the whole of
// one release).
func TestListIsOneRelease(t *testing.T) {
	tag := regexp.MustCompile(`/(packages-v[^/]+)/`)
	tags := map[string]bool{}
	for _, id := range IDs() {
		source, _ := Source(id)
		tags[tag.FindStringSubmatch(source)[1]] = true
	}
	if len(tags) != 1 {
		t.Errorf("the list mixes releases: %v", tags)
	}
}
