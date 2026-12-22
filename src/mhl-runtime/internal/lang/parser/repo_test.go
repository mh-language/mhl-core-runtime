package parser

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// forEachRepoSource calls f with every .mh/.mhl file of the repository and
// every ```mh block of its skills, named by their path from the repository's
// root. Outside the repository it skips the test; it fails it when it finds
// fewer than 100 sources (the corpus moved).
func forEachRepoSource(t *testing.T, f func(name, src string)) {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", "..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "src", "mhl-runtime", "go.mod")); err != nil {
		t.Skip("not inside the mhl-lang repository")
	}
	checked := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "target", "dist":
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(path)
		isSkill := ext == ".md" && strings.Contains(filepath.ToSlash(path), "/skills/")
		if ext != ".mh" && ext != ".mhl" && !isSkill {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if !isSkill {
			f(rel, string(raw))
			checked++
			return nil
		}
		for i, m := range mhSourceBlock.FindAllStringSubmatch(string(raw), -1) {
			f(rel+"#"+string(rune('0'+i%10)), m[1])
			checked++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 100 {
		t.Fatalf("checked only %d sources: is the corpus still where this test looks?", checked)
	}
}
