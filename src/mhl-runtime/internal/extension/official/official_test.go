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
	if got, want := InstallHint("mcp"), "install the official package with `mhl extension install mhl.mcp`"; got != want {
		t.Errorf("InstallHint(mcp) = %q, want %q", got, want)
	}
	if got := InstallHint("zzz"); got != "" {
		t.Errorf("InstallHint(zzz) = %q, want empty", got)
	}
}
