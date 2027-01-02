// Package lint statically analyzes .mh files for problems that today only
// surface at `mhl run` time (broken imports, calls to undeclared agents,
// misconfigured agents, syntax errors), and reports them with a file and
// line number instead of requiring an actual pipeline execution to hit them.
package lint

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/mh-language/mhl-core-runtime/internal/lang/mhfile"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
	"github.com/mh-language/mhl-core-runtime/internal/lang/types"
)

// Finding is one statically-detected problem in a .mh file.
type Finding struct {
	File    string
	Line    int
	Column  int
	Message string
	// Severity is SeverityError (the zero value) or SeverityWarning: a
	// warning is reported everywhere a finding is, but never fails
	// `mhl lint` or `mhl run --dry-run`.
	Severity Severity
}

// Severity grades a Finding.
type Severity string

const (
	// SeverityError is a program the runtime would reject or misrun.
	SeverityError Severity = ""
	// SeverityWarning is valid but discouraged: a style or design advice.
	SeverityWarning Severity = "warning"
)

// IsWarning reports whether f is only a warning.
func (f Finding) IsWarning() bool { return f.Severity == SeverityWarning }

// String formats the finding as "<file>:<line>: error: <message>" (or
// "warning:" for a warning).
func (f Finding) String() string {
	label := "error"
	if f.IsWarning() {
		label = "warning"
	}
	return fmt.Sprintf("%s:%d: %s: %s", f.File, f.Line, label, f.Message)
}

// File reads, parses and statically checks the .mh file at path. A read or
// parse failure is reported as a Finding rather than a Go error, so a single
// broken file never aborts a larger Dir scan.
func File(path string) []Finding {
	return file(path, nil)
}

// file is File, sharing resolved import modules through cache (nil: none).
func file(path string, cache *importCache) []Finding {
	src, err := os.ReadFile(path)
	if err != nil {
		return []Finding{{File: path, Message: err.Error()}}
	}
	return source(path, string(src), cache)
}

// Source parses and statically checks src as if it were the .mh file at
// path, without reading path off disk itself — path is still used to
// resolve relative import/use targets (mergeImports) and to label findings.
// This is what File delegates to, and it is also the seam an editor
// integration (see internal/lsp) needs: the buffer being edited may not
// match, or may not even exist, on disk yet.
func Source(path, src string) []Finding {
	return source(path, src, nil)
}

func source(path, src string, cache *importCache) []Finding {
	prog, err := parser.Parse(src)
	if err != nil {
		return []Finding{findingFromParseError(path, err)}
	}

	merged, findings := mergeImports(path, prog, cache)
	merged, partialFindings := mergePartials(path, merged)
	findings = append(findings, partialFindings...)
	findings = append(findings, checkPipelineEntry(path, merged)...)
	aliases, aliasErrs := types.Aliases(merged)
	for _, e := range aliasErrs {
		findings = append(findings, Finding{File: path, Line: e.Line, Column: e.Column, Message: e.Message})
	}
	findings = append(findings, checkAgentCalls(path, merged, aliases)...)
	findings = append(findings, checkRunCallArguments(path, merged, aliases)...)
	findings = append(findings, checkSpreadLiterals(path, merged)...)
	findings = append(findings, checkParallelGroups(path, merged)...)
	findings = append(findings, checkParallelMerges(path, merged)...)
	findings = append(findings, checkGates(path, merged)...)
	findings = append(findings, checkStages(path, merged)...)
	findings = append(findings, checkStageEntries(path, merged)...)
	findings = append(findings, checkStageInputs(path, merged)...)
	findings = append(findings, checkRebindings(path, merged)...)
	findings = append(findings, checkBaseOutsidePartial(path, merged)...)
	findings = append(findings, checkDiscardedResults(path, merged)...)
	findings = append(findings, checkPipelineGoto(path, merged)...)
	findings = append(findings, checkEntryRoutes(path, merged, aliases)...)
	findings = append(findings, checkPipelineProperties(path, merged)...)
	findings = append(findings, checkAgentProperties(path, merged, aliases)...)
	findings = append(findings, checkLoopControl(path, merged)...)
	findings = append(findings, checkAfterHookRefusals(path, merged)...)
	findings = append(findings, checkAgentExprNames(path, merged, aliases)...)
	findings = append(findings, checkPromptVariants(path, merged)...)
	findings = append(findings, checkAgentSkillsProperty(path, merged)...)
	findings = append(findings, checkAgentSystemPromptBody(path, merged, aliases)...)
	findings = append(findings, checkRouterProperties(path, merged)...)
	findings = append(findings, checkEvals(path, merged)...)
	findings = append(findings, checkRouterAgentRefs(path, merged)...)
	findings = append(findings, checkRouterDeciderRef(path, merged)...)
	findings = append(findings, checkRouterDecidable(path, merged)...)
	findings = append(findings, checkRouterSelectBody(path, merged, aliases)...)
	findings = append(findings, checkPipelineHookBody(path, merged, aliases)...)
	findings = append(findings, checkPipelineHookParamTypes(path, merged)...)
	findings = append(findings, checkDuplicateHooks(path, merged)...)
	findings = append(findings, checkUndefinedNames(path, merged, aliases)...)
	findings = append(findings, checkToolBlocks(path, merged, aliases)...)
	findings = append(findings, checkLoopStopWhen(path, merged)...)
	findings = append(findings, checkLoopMax(path, merged)...)
	findings = append(findings, checkLoopExit(path, merged)...)
	findings = append(findings, checkBlockLimits(path, merged)...)
	findings = append(findings, checkPipelineStepTimeout(path, merged)...)
	findings = append(findings, checkLimits(path, merged)...)
	findings = append(findings, checkPipelineContext(path, merged)...)
	findings = append(findings, checkContextVarsDeprecated(path, merged)...)
	findings = append(findings, checkPipelineInputTypes(path, merged, aliases)...)
	findings = append(findings, checkPipelineSignature(path, merged, aliases)...)
	findings = append(findings, checkPipelineAliases(path, merged, aliases)...)
	findings = append(findings, checkDescriptions(path, merged)...)
	findings = append(findings, checkToolMethodReturnTypes(path, merged, aliases)...)
	findings = append(findings, checkParamDefaults(path, merged)...)
	findings = append(findings, checkConstReassign(path, merged)...)
	findings = append(findings, checkExtensions(path, merged)...)
	findings = append(findings, checkExtensionCallerScope(path, merged)...)
	findings = append(findings, checkExtensionClients(path, merged)...)
	findings = append(findings, checkExtensible(path, merged)...)
	return findings
}

// Dir recursively scans dir for .mh files (sorted) and returns the
// concatenation of File(f) for every file found, in filename order.
func Dir(dir string) ([]Finding, error) {
	files, err := findMHLFiles(dir)
	if err != nil {
		return nil, err
	}
	// One cache for the whole scan: a module imported by many files is
	// parsed and resolved once (its findings are still reported once per
	// importing file, as before — see importCache).
	cache := newImportCache()
	var findings []Finding
	seen := map[Finding]bool{}
	for _, f := range files {
		// A finding inside an imported module is labelled with that
		// module's file (fileAt), so every file importing it — and the
		// module itself — reports the very same finding: keep the first.
		for _, finding := range file(f, cache) {
			if !seen[finding] {
				seen[finding] = true
				findings = append(findings, finding)
			}
		}
	}
	return findings, nil
}

// Files returns the .mh files under dir, recursively and sorted: the files
// Dir checks.
func Files(dir string) ([]string, error) { return findMHLFiles(dir) }

// findMHLFiles returns the sorted list of .mh files under dir (recursively).
func findMHLFiles(dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && mhfile.Is(path) {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}
