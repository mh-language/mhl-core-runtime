package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

// lintFix is `mhl lint --fix`: it rewrites the deprecated spellings of every
// .mh file under dir (lint.Fix) and reports each rewrite, and each spelling
// it left for the author, by file and line. With dryRun nothing is written.
// A file is replaced atomically and keeps its mode. A workflow whose
// definition digest the rewrite changed is named: a run of it stopped before
// the rewrite resumes only with --resume --force.
func lintFix(dir string, dryRun bool, out io.Writer) error {
	files, err := lint.Files(dir)
	if err != nil {
		return err
	}
	verb, rewritten, changed := "fixed", 0, 0
	if dryRun {
		verb = "would fix"
	}
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		fixed, rewrites, err := lint.Fix(path, string(src))
		if err != nil {
			fmt.Fprintf(out, "%s: not fixed: %v\n", path, err)
			continue
		}
		for _, r := range rewrites {
			if r.Skipped {
				fmt.Fprintf(out, "%s:%d: not fixed: %s\n", path, r.Line, r.Message)
				continue
			}
			rewritten++
			fmt.Fprintf(out, "%s:%d: %s: %s\n", path, r.Line, verb, r.Message)
		}
		if fixed == string(src) {
			continue
		}
		changed++
		for _, name := range digestChanges(string(src), fixed) {
			fmt.Fprintf(out, "%s: note: the definition of %q changes: a run of it stopped before this rewrite resumes only with --resume --force\n", path, name)
		}
		if dryRun {
			continue
		}
		if err := replaceFile(path, fixed); err != nil {
			return err
		}
	}
	switch {
	case rewritten == 0:
		fmt.Fprintln(out, "Nothing to fix.")
	case dryRun:
		fmt.Fprintf(out, "%d rewrite(s) in %d file(s) would be made; nothing was written.\n", rewritten, changed)
	default:
		fmt.Fprintf(out, "%d rewrite(s) made in %d file(s).\n", rewritten, changed)
	}
	return nil
}

// digestChanges names the pipelines and workflows declared in before whose
// definition digest differs in after.
func digestChanges(before, after string) []string {
	a, errA := parser.Parse(before)
	b, errB := parser.Parse(after)
	if errA != nil || errB != nil {
		return nil
	}
	var names []string
	seen := map[string]bool{}
	for _, d := range a.Decls {
		if d.Pipeline == nil || seen[d.Pipeline.Name] {
			continue
		}
		seen[d.Pipeline.Name] = true
		if runtime.DefinitionDigest(a, d.Pipeline.Name) != runtime.DefinitionDigest(b, d.Pipeline.Name) {
			names = append(names, d.Pipeline.Name)
		}
	}
	return names
}

// replaceFile writes content over path through a temporary file beside it,
// keeping path's mode.
func replaceFile(path, content string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".mhl-fix-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), info.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
