package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mh-language/mhl-core-runtime/internal/scaffold"
)

// runNew implements:
//
//	mhl new <type> [template] [path] [-o <path>] [--force]
//	mhl new list [type]
//	mhl new help
//
// It writes one .mh file from the catalogue embedded in this binary
// (internal/scaffold/new/<type>/<template>.mh): `mhl new agent cli-gemini`
// writes ./agent.mh. Without a template the type's default is used, so the
// one positional may be the output path instead (`mhl new prompt prompts/`).
// -o names the file, or a directory the file <type>.mh goes into; "-" prints
// the template. An existing file is never overwritten without --force.
func runNew(args []string, out io.Writer) error {
	if len(args) == 0 {
		return printCommandHelp(out, "new")
	}
	switch args[0] {
	case "help":
		return printCommandHelp(out, "new")
	case "list", "ls":
		return runNewList(args[1:], out)
	}

	typ := args[0]
	templates, err := scaffold.Templates(typ)
	if err != nil {
		return err
	}
	if len(templates) == 0 {
		return fmt.Errorf("unknown template type %q\n  types: %s\n  run `mhl new list` to see every template", typ, strings.Join(scaffold.TemplateTypes(), ", "))
	}

	var positional []string
	target, force := "", false
	rest := args[1:]
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		switch {
		case a == "-o" || a == "--output":
			if i+1 >= len(rest) {
				return fmt.Errorf("%s needs a path", a)
			}
			i++
			target = rest[i]
		case strings.HasPrefix(a, "--output="):
			target = strings.TrimPrefix(a, "--output=")
		case a == "--force" || a == "-f":
			force = true
		case a != "-" && strings.HasPrefix(a, "-"):
			return fmt.Errorf("unknown flag %q for `mhl new`", a)
		default:
			positional = append(positional, a)
		}
	}

	name := ""
	for _, p := range positional {
		_, isTemplate, err := scaffold.FindTemplate(typ, p)
		if err != nil {
			return err
		}
		switch {
		case isTemplate && name == "":
			name = p
		case target == "" && (name != "" || looksLikePath(p)):
			target = p
		case name == "" && !looksLikePath(p):
			return fmt.Errorf("unknown %s template %q\n  templates: %s", typ, p, templateNames(templates))
		default:
			return fmt.Errorf("unexpected argument %q", p)
		}
	}

	tpl, ok, err := scaffold.FindTemplate(typ, name)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("`mhl new %s` needs a template: %s", typ, templateNames(templates))
	}

	data := tpl.Render(Version)
	if target == "-" {
		_, err := out.Write(data)
		return err
	}
	file := newTargetFile(target, typ)
	created, err := scaffold.WriteTemplate(file, data, force)
	if err != nil {
		return err
	}
	if !created {
		return fmt.Errorf("%s already exists; pass --force to overwrite it, or -o <path> to write elsewhere", file)
	}

	fmt.Fprintf(out, "created %s (template %s)\n", file, tpl.ID())
	fmt.Fprintln(out, "next steps:")
	fmt.Fprintf(out, "  mhl lint %s\n", filepath.Dir(file))
	if tpl.HasTests() {
		fmt.Fprintf(out, "  mhl test %s\n", file)
	}
	if name == "" && len(templates) > 1 {
		fmt.Fprintf(out, "other %s templates: mhl new list %s\n", typ, typ)
	}
	return nil
}

// runNewList implements `mhl new list [type]`: every template, by type, with
// the default of each type marked.
func runNewList(args []string, out io.Writer) error {
	types := scaffold.TemplateTypes()
	if len(args) > 0 {
		templates, err := scaffold.Templates(args[0])
		if err != nil {
			return err
		}
		if len(templates) == 0 {
			return fmt.Errorf("unknown template type %q\n  types: %s", args[0], strings.Join(types, ", "))
		}
		types = []string{args[0]}
	}

	width := 0
	byType := map[string][]scaffold.Template{}
	for _, typ := range types {
		templates, err := scaffold.Templates(typ)
		if err != nil {
			return err
		}
		byType[typ] = templates
		for _, t := range templates {
			width = max(width, len(t.Name))
		}
	}
	for i, typ := range types {
		if i > 0 {
			fmt.Fprintln(out)
		}
		if summary := scaffold.TypeSummary(typ); summary != "" {
			fmt.Fprintf(out, "%s — %s\n", typ, summary)
		} else {
			fmt.Fprintln(out, typ)
		}
		for _, t := range byType[typ] {
			mark := ""
			if t.Default {
				mark = " (default)"
			}
			fmt.Fprintf(out, "  %-*s  %s%s\n", width, t.Name, t.Summary, mark)
		}
	}
	fmt.Fprintln(out, "\nusage: mhl new <type> [template] [-o <path>]")
	return nil
}

// looksLikePath tells an output path from a mistyped template name: a .mh
// file, anything with a separator, or a directory that exists.
func looksLikePath(s string) bool {
	if s == "-" || s == "." || s == ".." || strings.HasSuffix(s, ".mh") || strings.ContainsAny(s, `/\`) {
		return true
	}
	info, err := os.Stat(s)
	return err == nil && info.IsDir()
}

// newTargetFile resolves where the template goes: <type>.mh in the working
// directory by default, inside target when that is a directory (existing, or
// written with a trailing separator), else target itself.
func newTargetFile(target, typ string) string {
	base := typ + ".mh"
	if target == "" {
		return base
	}
	if strings.HasSuffix(target, "/") || strings.HasSuffix(target, string(filepath.Separator)) {
		return filepath.Join(target, base)
	}
	if info, err := os.Stat(target); err == nil && info.IsDir() {
		return filepath.Join(target, base)
	}
	return target
}

func templateNames(templates []scaffold.Template) string {
	names := make([]string, len(templates))
	for i, t := range templates {
		names[i] = t.Name
	}
	return strings.Join(names, ", ")
}
