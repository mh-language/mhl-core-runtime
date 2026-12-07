package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

const sampleList = `{
  "extensions": {
    "mhl.a2a": "https://example.test/download/packages-v1.1.0/mhl-a2a.tar.gz#sha256=7a3deb8456189f06ff24e3f9cd7879efa7b6367cfd5d3657d69c38b96c580dda",
    "mhl.mcp": "https://example.test/download/packages-v1.1.0/mhl-mcp.tar.gz#sha256=80e3c4c518fa4f617e90f2e9bc4f008736c32a3a2df974f7426eccef8aafad61"
  },
  "kinds": {
    "a2a": "mhl.a2a",
    "mcp": "mhl.mcp"
  }
}
`

type fakeExt struct{ id, version, archive string }

// fakeRelease builds the release.json and SHA256SUMS a packages-v* release
// publishes for exts, as package_release.py writes them.
func fakeRelease(t *testing.T, tag string, exts ...fakeExt) map[string][]byte {
	t.Helper()
	type entry struct {
		ID      string `json:"id"`
		Version string `json:"version"`
		Archive string `json:"archive"`
		SHA256  string `json:"sha256"`
	}
	sums := map[string]string{}
	var entries []entry
	for _, e := range exts {
		d := digest([]byte("archive of " + e.id + " " + e.version))
		entries = append(entries, entry{e.id, e.version, e.archive, d})
		sums[e.archive] = d
	}
	rel, err := json.MarshalIndent(map[string]any{"schema_version": 1, "tag": tag, "extensions": entries}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	sums["release.json"] = digest(rel)
	names := make([]string, 0, len(sums))
	for n := range sums {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		fmt.Fprintf(&b, "%s  %s\n", sums[n], n)
	}
	return map[string][]byte{"release.json": rel, "SHA256SUMS": []byte(b.String())}
}

func serve(t *testing.T, tag string, files map[string][]byte) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, ok := strings.CutPrefix(r.URL.Path, "/"+tag+"/")
		body, found := files[name]
		if !ok || !found {
			http.NotFound(w, r)
			return
		}
		w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func writeList(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "extensions.json")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

var v120 = []fakeExt{
	{"mhl.a2a", "1.1.0", "mhl-a2a.tar.gz"},
	{"mhl.mcp", "1.0.2", "mhl-mcp.tar.gz"},
	{"mhl.data.sqlite", "1.0.1", "mhl-sql-sqlite.tar.gz"},
}

func TestRelistsAtTheRelease(t *testing.T) {
	files := fakeRelease(t, "packages-v1.2.0", v120...)
	base := serve(t, "packages-v1.2.0", files)
	list := writeList(t, sampleList)

	var out bytes.Buffer
	if err := run(context.Background(), "packages-v1.2.0", list, base, http.DefaultClient, &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	var got struct {
		Extensions map[string]string `json:"extensions"`
		Kinds      map[string]string `json:"kinds"`
	}
	b, _ := os.ReadFile(list)
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	for _, e := range v120 {
		want := base + "/packages-v1.2.0/" + e.archive + "#sha256=" + digest([]byte("archive of "+e.id+" "+e.version))
		if got.Extensions[e.id] != want {
			t.Errorf("%s = %q, want %q", e.id, got.Extensions[e.id], want)
		}
	}
	if len(got.Extensions) != len(v120) {
		t.Errorf("extensions = %v: want every package of the release", got.Extensions)
	}
	if got.Kinds["a2a"] != "mhl.a2a" || got.Kinds["mcp"] != "mhl.mcp" || len(got.Kinds) != 2 {
		t.Errorf("kinds changed: %v", got.Kinds)
	}
	for _, want := range []string{"mhl.a2a 1.1.0: " + base, "mhl.mcp 1.0.2: " + base, "mhl.data.sqlite 1.0.1: added, " + base, "now lists packages-v1.2.0"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output = %q, want %q", out.String(), want)
		}
	}

	// A second run finds nothing to do and leaves the file as it is.
	out.Reset()
	if err := run(context.Background(), "packages-v1.2.0", list, base, http.DefaultClient, &out); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if again, _ := os.ReadFile(list); !bytes.Equal(again, b) || !strings.Contains(out.String(), "already lists packages-v1.2.0") {
		t.Fatalf("second run changed the list or said %q", out.String())
	}
}

// Pointing the runtime's own list at the release it already names gives back
// the same bytes: the rewrite keeps the file's layout, key order and "kinds".
func TestRewriteKeepsTheListsFormat(t *testing.T) {
	path := filepath.Join("..", "..", "internal", "extension", "official", "extensions.json")
	orig, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var list struct {
		Extensions map[string]string `json:"extensions"`
	}
	if err := json.Unmarshal(orig, &list); err != nil {
		t.Fatal(err)
	}
	source := regexp.MustCompile(`^(.+)/(packages-v[^/]+)/([^/#]+)#sha256=([0-9a-f]{64})$`)
	var rel release
	sums := map[string]string{}
	relBase := ""
	for id, s := range list.Extensions {
		m := source.FindStringSubmatch(s)
		if m == nil {
			t.Fatalf("%s: unexpected source %q", id, s)
		}
		relBase, rel.Tag = m[1]+"/"+m[2], m[2]
		rel.Extensions = append(rel.Extensions, struct {
			ID      string `json:"id"`
			Version string `json:"version"`
			Archive string `json:"archive"`
			SHA256  string `json:"sha256"`
		}{id, "x", m[3], m[4]})
		sums[m[3]] = m[4]
	}
	got, _, err := relist(orig, rel, sums, relBase)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, orig) {
		t.Fatalf("rewrite changed the format:\n%s\nwant:\n%s", got, orig)
	}
}

func TestRefusesAndLeavesTheListAlone(t *testing.T) {
	good := fakeRelease(t, "packages-v1.2.0", v120...)
	cases := []struct {
		name  string
		tag   string
		files func() map[string][]byte
		want  string
	}{
		{"not a packages tag", "v1.2.0", nil, `the tag must be packages-vMAJOR.MINOR.PATCH, got "v1.2.0"`},
		{"no such release", "packages-v9.9.9", nil, "404"},
		{"release.json not in its sums", "packages-v1.2.0", func() map[string][]byte {
			return map[string][]byte{"SHA256SUMS": good["SHA256SUMS"], "release.json": append(bytes.Clone(good["release.json"]), ' ')}
		}, "release.json does not match its SHA256SUMS entry"},
		{"release.json for another tag", "packages-v1.2.0", func() map[string][]byte {
			return fakeRelease(t, "packages-v1.1.9", v120...)
		}, `is for "packages-v1.1.9", not "packages-v1.2.0"`},
		{"a listed package is missing", "packages-v1.2.0", func() map[string][]byte {
			return fakeRelease(t, "packages-v1.2.0", v120[0], v120[2])
		}, `packages-v1.2.0 has no package "mhl.mcp" (it has mhl.a2a, mhl.data.sqlite)`},
		{"a package listed twice in release.json", "packages-v1.2.0", func() map[string][]byte {
			return fakeRelease(t, "packages-v1.2.0", append(v120, fakeExt{"mhl.mcp", "1.0.3", "mhl-mcp-2.tar.gz"})...)
		}, `release.json lists "mhl.mcp" twice`},
		{"archive digest disagrees", "packages-v1.2.0", func() map[string][]byte {
			f := fakeRelease(t, "packages-v1.2.0", v120...)
			sums := strings.Replace(string(f["SHA256SUMS"]), digest([]byte("archive of mhl.mcp 1.0.2")), strings.Repeat("0", 64), 1)
			return map[string][]byte{"SHA256SUMS": []byte(sums), "release.json": f["release.json"]}
		}, "mhl-mcp.tar.gz's sha256 in release.json does not match SHA256SUMS"},
		{"malformed sums", "packages-v1.2.0", func() map[string][]byte {
			return map[string][]byte{"SHA256SUMS": []byte("nope\n"), "release.json": good["release.json"]}
		}, `malformed line "nope"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := good
			if c.files != nil {
				files = c.files()
			}
			base := serve(t, "packages-v1.2.0", files)
			list := writeList(t, sampleList)
			var out bytes.Buffer
			err := run(context.Background(), c.tag, list, base, http.DefaultClient, &out)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			if b, _ := os.ReadFile(list); string(b) != sampleList {
				t.Fatalf("a refused run rewrote the list:\n%s", b)
			}
		})
	}
}
