// Command official-list points the runtime's official package list,
// internal/extension/official/extensions.json, at a packages-v* release: every
// package of that release is listed, with its archive URL and `#sha256=`. It is
// what `make official-list TAG=packages-vX.Y.Z` runs (docs/RELEASING.md,
// "Listing a release in the runtime").
//
// The release's release.json says which archive and digest each package id
// has; its SHA256SUMS must cover release.json itself and agree with every
// digest used. Only the list's "extensions" change: a package new in the
// release is added, an id the list has and the release lacks is an error (a
// project that installs it by id would lose it, so nothing is dropped
// silently), and "kinds" is kept as is. On any error the file is not touched.
// It never downloads an archive: `make official-list` runs `make
// official-extensions` next, which downloads the ones the tests use and checks
// each against the hash written here.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

const defaultBase = "https://github.com/mh-language/mhl-core-runtime/releases/download"

// tagPattern is package_release.py's check_tag: packages-v and a semantic
// version, prerelease and build optional.
var tagPattern = regexp.MustCompile(`^packages-v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)` +
	`(?:-(?:0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(?:\.(?:0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*)?` +
	`(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)

var (
	sumLine   = regexp.MustCompile(`^([0-9a-f]{64})  ([A-Za-z0-9_.-]+)$`)
	hexDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
	assetName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
)

// maxAsset caps what is read of SHA256SUMS or release.json.
const maxAsset = 1 << 20

func main() {
	tag := flag.String("tag", "", "the packages-vX.Y.Z release to list")
	list := flag.String("list", "internal/extension/official/extensions.json", "the list to rewrite")
	base := flag.String("base", defaultBase, "release download URL: assets are read from <base>/<tag>/<name>")
	flag.Parse()
	if err := run(context.Background(), *tag, *list, *base, &http.Client{Timeout: 60 * time.Second}, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "official-list:", err)
		os.Exit(1)
	}
}

// release is the part of a packages-v* release.json this reads.
type release struct {
	Tag        string `json:"tag"`
	Extensions []struct {
		ID      string `json:"id"`
		Version string `json:"version"`
		Archive string `json:"archive"`
		SHA256  string `json:"sha256"`
	} `json:"extensions"`
}

func run(ctx context.Context, tag, listPath, base string, hc *http.Client, out io.Writer) error {
	if !tagPattern.MatchString(tag) {
		return fmt.Errorf("the tag must be packages-vMAJOR.MINOR.PATCH, got %q", tag)
	}
	old, err := os.ReadFile(listPath)
	if err != nil {
		return err
	}
	relBase := strings.TrimSuffix(base, "/") + "/" + tag

	sumsBody, err := fetch(ctx, hc, relBase+"/SHA256SUMS")
	if err != nil {
		return err
	}
	sums, err := parseSums(sumsBody)
	if err != nil {
		return fmt.Errorf("%s/SHA256SUMS: %w", relBase, err)
	}
	relBody, err := fetch(ctx, hc, relBase+"/release.json")
	if err != nil {
		return err
	}
	if want, ok := sums["release.json"]; !ok || digest(relBody) != want {
		return fmt.Errorf("%s/release.json does not match its SHA256SUMS entry", relBase)
	}
	var rel release
	if err := json.Unmarshal(relBody, &rel); err != nil {
		return fmt.Errorf("%s/release.json: %w", relBase, err)
	}
	if rel.Tag != tag {
		return fmt.Errorf("%s/release.json is for %q, not %q", relBase, rel.Tag, tag)
	}

	updated, notes, err := relist(old, rel, sums, relBase)
	if err != nil {
		return err
	}
	if bytes.Equal(updated, old) {
		fmt.Fprintf(out, "%s already lists %s\n", listPath, tag)
		return nil
	}
	info, err := os.Stat(listPath)
	if err != nil {
		return err
	}
	if err := os.WriteFile(listPath, updated, info.Mode().Perm()); err != nil {
		return err
	}
	for _, n := range notes {
		fmt.Fprintln(out, n)
	}
	fmt.Fprintf(out, "%s now lists %s\n", listPath, tag)
	return nil
}

// relist returns the list with "extensions" holding every package of rel,
// each pointed at its archive under relBase, and one note per package.
func relist(list []byte, rel release, sums map[string]string, relBase string) ([]byte, []string, error) {
	dec := json.NewDecoder(bytes.NewReader(list))
	dec.UseNumber()
	var top map[string]any
	if err := dec.Decode(&top); err != nil {
		return nil, nil, fmt.Errorf("reading the list: %w", err)
	}
	listed, ok := top["extensions"].(map[string]any)
	if !ok {
		return nil, nil, errors.New(`the list has no "extensions" object`)
	}

	byID := make(map[string]int, len(rel.Extensions))
	available := make([]string, 0, len(rel.Extensions))
	for i, ext := range rel.Extensions {
		if _, dup := byID[ext.ID]; dup {
			return nil, nil, fmt.Errorf("%s: release.json lists %q twice", rel.Tag, ext.ID)
		}
		byID[ext.ID] = i
		available = append(available, ext.ID)
	}
	sort.Strings(available)
	if len(available) == 0 {
		return nil, nil, fmt.Errorf("%s: release.json lists no package", rel.Tag)
	}
	for id := range listed {
		if _, ok := byID[id]; !ok {
			return nil, nil, fmt.Errorf("%s has no package %q (it has %s)", rel.Tag, id, strings.Join(available, ", "))
		}
	}

	extensions := make(map[string]string, len(available))
	notes := make([]string, 0, len(available))
	for _, id := range available {
		ext := rel.Extensions[byID[id]]
		if !assetName.MatchString(ext.Archive) || !hexDigest.MatchString(ext.SHA256) {
			return nil, nil, fmt.Errorf("%s: release.json has an invalid archive or sha256 for %q", rel.Tag, id)
		}
		if sums[ext.Archive] != ext.SHA256 {
			return nil, nil, fmt.Errorf("%s: %s's sha256 in release.json does not match SHA256SUMS", rel.Tag, ext.Archive)
		}
		source := relBase + "/" + ext.Archive + "#sha256=" + ext.SHA256
		extensions[id] = source
		switch prev, had := listed[id]; {
		case !had:
			notes = append(notes, fmt.Sprintf("%s %s: added, %s", id, ext.Version, source))
		case prev == source:
			notes = append(notes, fmt.Sprintf("%s %s: unchanged", id, ext.Version))
		default:
			notes = append(notes, fmt.Sprintf("%s %s: %s", id, ext.Version, source))
		}
	}
	top["extensions"] = extensions

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(top); err != nil {
		return nil, nil, err
	}
	return buf.Bytes(), notes, nil
}

// parseSums reads a SHA256SUMS file as package_release.py writes it: one
// "<sha256>  <name>" per line, each name once.
func parseSums(b []byte) (map[string]string, error) {
	sums := map[string]string{}
	for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		m := sumLine.FindStringSubmatch(line)
		if m == nil {
			return nil, fmt.Errorf("malformed line %q", line)
		}
		if _, dup := sums[m[2]]; dup {
			return nil, fmt.Errorf("%s is listed twice", m[2])
		}
		sums[m[2]] = m[1]
	}
	return sums, nil
}

func fetch(ctx context.Context, hc *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "mhl-official-list")
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAsset+1))
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", url, err)
	}
	if len(body) > maxAsset {
		return nil, fmt.Errorf("GET %s: larger than %d bytes", url, maxAsset)
	}
	return body, nil
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
