// Package scaffold holds what `mhl init` writes into a new project: a runnable
// sample (main.mh), the mhl agent skills (.mhl/skills), an AGENTS.md pointing an
// AI agent at them, a .gitignore for run state, and mhlproj.json recording the
// mhl version that created the project.
//
// The skills are a checked-in copy of the repository's skills/mhl-* (go:embed
// cannot reach outside the module); `make sync-skills` refreshes it and
// TestEmbeddedSkillsMatchRepo fails while the two differ.
package scaffold

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// Paths, relative to the project directory, of the files Write creates.
const (
	MainFile    = "main.mh"
	ProjectFile = "mhlproj.json"
	AgentsFile  = "AGENTS.md"
	IgnoreFile  = ".gitignore"
	SkillsDir   = ".mhl/skills"
)

//go:embed template/main.mh template/AGENTS.md template/gitignore
var templates embed.FS

//go:embed skills
var skills embed.FS

// Project is the content of mhlproj.json. It is a record only: nothing reads it
// yet. MHL is the version of the mhl binary that ran `mhl init`; Skills is the
// version of the skills it wrote into .mhl/skills — the same value today, kept
// apart so a later skills refresh can move one without the other.
type Project struct {
	MHL    string `json:"mhl"`
	Skills string `json:"skills"`
}

// Report lists what Write did, as paths relative to the project directory.
// Skills holds the names of the skill folders it wrote at least one file of;
// their individual files are not repeated in Created.
type Report struct {
	Created []string
	Skills  []string
	Skipped []string
}

type file struct {
	path     string // slash-separated, relative to the project directory
	data     []byte
	required bool // an existing one aborts Write instead of being skipped
	skill    string
}

// Write scaffolds a project in dir, creating it if needed. version is the mhl
// version recorded in mhlproj.json ("v2.1.0" and "2.1.0" both record "2.1.0").
//
// It never overwrites anything. An existing main.mh or mhlproj.json means the
// directory already holds a project: Write returns an error before writing any
// file. Any other file that already exists (AGENTS.md, .gitignore, a skill
// file) is left untouched and listed in Report.Skipped, so `mhl init` also
// works inside an existing repository.
func Write(dir, version string) (*Report, error) {
	files, err := projectFiles(version)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("creating %s: %w", dir, err)
	}
	for _, f := range files {
		if !f.required {
			continue
		}
		p := filepath.Join(dir, filepath.FromSlash(f.path))
		if _, err := os.Lstat(p); err == nil {
			return nil, fmt.Errorf("%s already exists; mhl init never overwrites an existing file", p)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("checking %s: %w", p, err)
		}
	}

	report := &Report{}
	seen := map[string]bool{}
	for _, f := range files {
		created, err := create(filepath.Join(dir, filepath.FromSlash(f.path)), f.data)
		if err != nil {
			return report, err
		}
		rel := filepath.FromSlash(f.path)
		switch {
		case !created && f.required:
			return report, fmt.Errorf("%s already exists; mhl init never overwrites an existing file", filepath.Join(dir, rel))
		case !created:
			report.Skipped = append(report.Skipped, rel)
		case f.skill != "":
			if !seen[f.skill] {
				seen[f.skill] = true
				report.Skills = append(report.Skills, f.skill)
			}
		default:
			report.Created = append(report.Created, rel)
		}
	}
	return report, nil
}

// create writes data to p unless p already exists, reporting whether it did.
// O_EXCL makes the existence check and the creation one step.
func create(p string, data []byte) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return false, fmt.Errorf("creating %s: %w", filepath.Dir(p), err)
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("writing %s: %w", p, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return false, fmt.Errorf("writing %s: %w", p, err)
	}
	if err := f.Close(); err != nil {
		return false, fmt.Errorf("writing %s: %w", p, err)
	}
	return true, nil
}

// projectFiles is every file Write creates, in creation order: the two
// required ones first, then the rest.
func projectFiles(version string) ([]file, error) {
	project, err := ProjectJSON(version)
	if err != nil {
		return nil, err
	}
	files := []file{
		{path: MainFile, data: mustTemplate("main.mh"), required: true},
		{path: ProjectFile, data: project, required: true},
		{path: AgentsFile, data: mustTemplate("AGENTS.md")},
		{path: IgnoreFile, data: mustTemplate("gitignore")},
	}
	err = fs.WalkDir(skills, "skills", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := skills.ReadFile(p)
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(p, "skills/")
		files = append(files, file{
			path:  path.Join(SkillsDir, rel),
			data:  data,
			skill: strings.SplitN(rel, "/", 2)[0],
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("reading embedded skills: %w", err)
	}
	return files, nil
}

// ProjectJSON renders mhlproj.json for version, indented, with a final newline.
func ProjectJSON(version string) ([]byte, error) {
	v := normalizeVersion(version)
	data, err := json.MarshalIndent(Project{MHL: v, Skills: v}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// SkillNames returns the embedded skill folder names, sorted.
func SkillNames() []string {
	entries, err := skills.ReadDir("skills")
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names
}

// normalizeVersion drops the leading "v" the Makefile's `git describe` adds
// (GoReleaser injects the bare number), so a project records the same string
// whichever build made the binary. An empty version is "dev", the default of a
// plain `go build`.
func normalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "dev"
	}
	if len(v) > 1 && v[0] == 'v' && v[1] >= '0' && v[1] <= '9' {
		return v[1:]
	}
	return v
}

func mustTemplate(name string) []byte {
	data, err := templates.ReadFile("template/" + name)
	if err != nil {
		panic(fmt.Sprintf("scaffold: missing embedded template %s: %v", name, err))
	}
	return data
}
