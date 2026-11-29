package scaffold

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// repoSkills is the repository's skills/ directory, seen from this package.
const repoSkills = "../../../../skills"

// TestEmbeddedSkillsMatchRepo keeps the copy `mhl init` embeds identical to
// the repository's skills/mhl-*: same files, same bytes. Edit skills/, then
// run `make sync-skills` from src/mhl-runtime.
func TestEmbeddedSkillsMatchRepo(t *testing.T) {
	if _, err := os.Stat(repoSkills); err != nil {
		t.Skipf("no repository skills/ to compare against: %v", err)
	}

	want := map[string][]byte{}
	dirs, err := filepath.Glob(filepath.Join(repoSkills, "mhl-*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || d.Name() == ".DS_Store" {
				return err
			}
			rel, err := filepath.Rel(repoSkills, p)
			if err != nil {
				return err
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			want[filepath.ToSlash(rel)] = data
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	got := map[string][]byte{}
	err = fs.WalkDir(skills, "skills", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := skills.ReadFile(p)
		if err != nil {
			return err
		}
		got[strings.TrimPrefix(p, "skills/")] = data
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	var drift []string
	for p, w := range want {
		g, ok := got[p]
		switch {
		case !ok:
			drift = append(drift, "missing from the embedded copy: "+p)
		case !bytes.Equal(g, w):
			drift = append(drift, "differs from skills/: "+p)
		}
	}
	for p := range got {
		if _, ok := want[p]; !ok {
			drift = append(drift, "no longer in skills/: "+p)
		}
	}
	if len(drift) > 0 {
		sort.Strings(drift)
		t.Fatalf("internal/scaffold/skills is out of date; run `make sync-skills` in src/mhl-runtime:\n  %s",
			strings.Join(drift, "\n  "))
	}
}

func TestProjectJSONNormalizesTheVersion(t *testing.T) {
	cases := map[string]string{
		"v2.1.0":                 "2.1.0",
		"2.1.0":                  "2.1.0",
		"v2.1.0-3-gabc123-dirty": "2.1.0-3-gabc123-dirty",
		"dev":                    "dev",
		"":                       "dev",
		"f0bcb83":                "f0bcb83",
	}
	for in, want := range cases {
		data, err := ProjectJSON(in)
		if err != nil {
			t.Fatalf("ProjectJSON(%q): %v", in, err)
		}
		var p Project
		if err := json.Unmarshal(data, &p); err != nil {
			t.Fatalf("ProjectJSON(%q) is not JSON: %v\n%s", in, err, data)
		}
		if p.MHL != want || p.Skills != want {
			t.Errorf("ProjectJSON(%q) = %+v, want mhl and skills %q", in, p, want)
		}
		if !bytes.HasSuffix(data, []byte("}\n")) {
			t.Errorf("ProjectJSON(%q) should end with a newline: %q", in, data)
		}
	}
}

func TestSkillNamesListsEveryEmbeddedSkill(t *testing.T) {
	names := SkillNames()
	if len(names) == 0 {
		t.Fatal("no embedded skills")
	}
	for _, name := range names {
		if _, err := skills.ReadFile("skills/" + name + "/SKILL.md"); err != nil {
			t.Errorf("skill %s has no SKILL.md: %v", name, err)
		}
	}
	if !sort.StringsAreSorted(names) {
		t.Errorf("SkillNames() not sorted: %v", names)
	}
}
