"""Language regression suite: this tree against a release (`make regress`).

It builds `mhl` and tools/regress/probe twice, once from this working tree
and once from a release tag (git archive). It feeds both the same corpus and
reports every place where they differ:

  every .mh / .mhl file git knows here (tracked or untracked, not ignored),
  every ```mh / ```mh-fragment block of skills/, every
  <code class="language-mhl"> block of docs/site, fragments included, and
  programs generated here (GENERATED CASES below): every operator between
  values of every kind, every value method and pure json/time/html operation
  of the base's LSP catalogue, on edge-case receivers and arguments.

It runs these stages:

  probe    in process, per file: the parsed program (every field, positions
           included), the parse error, lint findings, `mhl graph` and
           `--merged`, and per pipeline / workflow / alias the definition digest
           and the runtime's projection of it.
  mutants  the same, parse only, for broken versions of every source:
           truncated, unbalanced, with a character the language does not allow.
  cli      the binaries, per workflow: `run` in jsonl / json / text, with its
           declared inputs given and not, with an undeclared one, `--dry-run`,
           `--resume` of a run that paused. Per file: `test`. Per directory:
           `serve mcp` (initialize, tools/list, resources/list). Then `lint`,
           `test` and `eval` over sample/, as make functional-test runs them.

The cli stage runs five passes side by side, each in its own copy of the
corpus (a git repository of its own, so git sees the same commit everywhere):
  base, base-again  the release twice. Lines that differ between the two
                    (randomness, races) are masked in every pass. A key whose
                    shape differs passes when the head agrees with either
                    base pass, or with the base in one of three reruns side
                    by side; else it is reported as flaky.
  head-off          this tree, MHL_PARSE_CACHE=off
  head-cold         this tree, an empty parse cache, filled as the pass goes
  head-warm         this tree, a cache primed by a dry run of every file. The
                    pass must rewrite none of those records: every one was hit.
Each head pass is compared with base. A difference is run again twice, on both
sides at once: it fails the suite only if it shows every time, else it is
reported as flaky.

Outputs are compared after normalization: the pass directory, uuids, 32-hex
ids, timestamps, durations and timing fields are masked. Lines of jsonl that
only arrive in another order (parallel branches) count as equal. A difference
explained by an entry of INTENDED (a change the CHANGELOG announces), or by
one of NEW_SYNTAX (a source the base cannot parse because it uses syntax added
since), is listed under its name and does not fail the suite. Anything else
fails it.

usage: python3 -I tools/regress/regress.py [--base vX.Y.Z] [--work DIR]
           [--bundled DIR] [--stages probe,mutants,cli] [-j N]

Exit status: 0 when nothing differs but INTENDED, 1 otherwise, 2 on a setup
error. The report is <work>/report.json; <work>/runs keeps each pass's tree.
"""

import argparse
import concurrent.futures
import difflib
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import time
from pathlib import Path

RUNTIME = Path(__file__).resolve().parents[2]
REPO = RUNTIME.parents[1]
WORK = RUNTIME / "dist/regress"
MODULE = "github.com/mh-language/mhl-core-runtime"
LDFLAGS = "-s -w -X %s/internal/cli.Version=regress" % MODULE
TIMEOUT = 60

# --- intended differences ----------------------------------------------------
#
# Each entry names a change the CHANGELOG announces, and rewrites the base's
# output and the head's so that this one change no longer shows. A key whose
# outputs agree only once an entry is applied is reported under that entry.

LEXER_POS = re.compile(r"\b(\d+):(\d+): lexer: invalid input text")
LEXER_MSG = "lexer: invalid input text"


def _lexer_position(v, side):
    """Fixed, "A character the language does not allow is reported where it
    is": the base put every lexer error at 1:1, the head at the character.
    The base's position is masked only where it is 1:1."""
    if isinstance(v, str):
        if side == "base":
            return LEXER_POS.sub(lambda m: "<pos>: " + LEXER_MSG if m.group(1, 2) == ("1", "1") else m.group(0), v)
        return LEXER_POS.sub("<pos>: " + LEXER_MSG, v)
    if isinstance(v, list):
        return [_lexer_position(x, side) for x in v]
    if isinstance(v, dict):
        out = {k: _lexer_position(x, side) for k, x in v.items()}
        if any(isinstance(x, str) and LEXER_MSG in x for x in v.values()):
            for k in ("line", "column", "Line", "Column"):
                if k in out and (side == "head" or out[k] == 1):
                    out[k] = "<pos>"
        return out
    return v


# an HTML start tag with its attributes: its < as is or as json.stringify
# writes it (\u003c), its quotes however many times escaped (a jsonl log
# line, a --format json "log" field)
HTML_TAG = re.compile(r'(<|\\+u003c)([A-Za-z][\w-]*)((?:\s+[\w:.-]+=(\\*")(?:(?!\4).)*?\4)+)')
HTML_ATTR = re.compile(r'\s+([\w:.-]+)=(\\*")(?:(?!\2).)*?\2')


def _html_attribute_order(v, side):
    """Fixed, "html.to_html gives the same string for the same node": the
    base wrote an element's attributes in map order, a different one from run
    to run; the head writes them in name order. Both sides' tags are given
    their attributes in name order."""
    if isinstance(v, str):
        if "<" not in v and "u003c" not in v:
            return v
        return HTML_TAG.sub(lambda m: m.group(1) + m.group(2) + "".join(
            a.group(0) for a in sorted(HTML_ATTR.finditer(m.group(3)), key=lambda a: a.group(1))), v)
    if isinstance(v, list):
        return [_html_attribute_order(x, side) for x in v]
    if isinstance(v, dict):
        return {k: _html_attribute_order(x, side) for k, x in v.items()}
    return v


def _router_body_expected(v, side):
    """Added, "A router's select hook is written `on select(prompt) { ... }`":
    a parse error inside a router body now lists the hook among what it
    expected."""
    if isinstance(v, str):
        return v.replace('(expected "{" (PipelineHook | Property)* "}")', '(expected "{" Property* "}")')
    if isinstance(v, list):
        return [_router_body_expected(x, side) for x in v]
    if isinstance(v, dict):
        return {k: _router_body_expected(x, side) for k, x in v.items()}
    return v


def _router_event(v, side):
    """Added, "A router's decisions are visible": --format jsonl has a
    "router" event per decision, which the base did not write."""
    if isinstance(v, list):
        return [_router_event(x, side) for x in v if not (isinstance(x, dict) and x.get("type") == "router")]
    if isinstance(v, dict):
        return {k: _router_event(x, side) for k, x in v.items()}
    return v


# The generated cases of natives.mh that hand a calendar day to a time.*
# operation, by their number: read once from the corpus.
DATE_CASE = re.compile(r'log\.info\("(\d+) " \+ json\.stringify\(time\.\w+\([^\n]*"\d{4}-\d{2}-\d{2}"')
_date_cases = None


def date_cases():
    global _date_cases
    if _date_cases is None:
        f = WORK / "corpus/blocks/generated/natives.mh"
        nums = DATE_CASE.findall(f.read_text()) if f.exists() else []
        _date_cases = re.compile(r'(\[INFO\] (?:%s) )(?:(?!\\n).)*' % "|".join(nums)) if nums else False
    return _date_cases


def _time_reads_a_date(v, side, top=True):
    """Added, "`time.*` reads a calendar day": time.add("2024-02-29", 1h)
    and the like raised in the base and answer in the head. The log line of
    each generated case that gives a time.* operation a calendar day is
    blanked on both sides, so those cases are not compared until the base
    reads a day too (the unit tests cover them). Only in the output of
    natives.mh, known by the message of its `time.add()` case."""
    if top:
        cases = date_cases()
        if not cases or "time.add requires a string value" not in json.dumps(v, ensure_ascii=False, default=str):
            return v
    if isinstance(v, str):
        return date_cases().sub(lambda m: m.group(1) + "<a calendar day in time.*>", v) if "[INFO] " in v else v
    if isinstance(v, list):
        return [_time_reads_a_date(x, side, False) for x in v]
    if isinstance(v, dict):
        return {k: _time_reads_a_date(x, side, False) for k, x in v.items()}
    return v


# The warning the head gives a declaration whose package is new in the official
# list and not installed, known by the command it names.
NEW_PACKAGE_HINTS = (
    "mhl extension install mhl.mail.smtp",
    "mhl extension install mhl.browser.playwright",
)


def _new_package_hint(v, side):
    """Changed, "`mhl extension install` installs the official packages of
    `packages-v1.7.0`" (`mhl.mail.smtp`) and `packages-v1.8.0`
    (`mhl.browser.playwright`): a declaration that names a package the list
    gained, with none installed, gets a warning with the install command,
    where the base, which does not know the id, says nothing. The
    warning is dropped: a diagnostic, lint's whole answer when it was the
    only finding (the base's is null), and in --dry-run the block around it
    when it held nothing else."""
    return _drop_warnings(v, lambda s: any(h in s for h in NEW_PACKAGE_HINTS))


# The warnings the head gives an agent hook written as a property and a
# router called by its older name, known by their wording.
AGENT_HOOK_DEPRECATIONS = re.compile(
    r"`(before|after|system_prompt): \(\.\.\.\) -> \{ \.\.\. \}` is deprecated|\.delegate\(\.\.\.\)` is deprecated")


def _agent_hook_deprecated(v, side):
    """Added, "An agent's hooks are written as event handlers", and
    Deprecated, "`Router.delegate(...)`": the property spelling of an agent
    hook and a `.delegate(...)` call each get a warning, where the base says
    nothing. The warning is dropped, as a new package's is."""
    return _drop_warnings(v, lambda s: bool(AGENT_HOOK_DEPRECATIONS.search(s)))


def _agent_body_expected(v, side):
    """Added, "An agent's hooks are written as event handlers": a parse error
    inside an agent body now lists the hook among what it expected."""
    if isinstance(v, str):
        return v.replace('(("input" PipelineInput) | PipelineHook | Property)*', '(("input" PipelineInput) | Property)*')
    if isinstance(v, list):
        return [_agent_body_expected(x, side) for x in v]
    if isinstance(v, dict):
        return {k: _agent_body_expected(x, side) for k, x in v.items()}
    return v


def _agent_doc(v, side):
    """Added, "The `///` lines above an `agent` or a `router` are its
    description": the parsed agent and router carry that text (Doc), a field
    the base does not have."""
    if isinstance(v, list):
        return [_agent_doc(x, side) for x in v]
    if isinstance(v, dict):
        out = {}
        for k, x in v.items():
            if k in ("Agent", "Router") and isinstance(x, dict):
                x = {f: y for f, y in x.items() if f != "Doc"}
            out[k] = _agent_doc(x, side)
        return out
    return v


def _router_select_deprecation(v, side):
    """Fixed, "the warning for a router's `select:` property named the new
    spelling as the deprecated one": both sides are read with the fixed
    wording."""
    if isinstance(v, str):
        return v.replace("`on select(prompt) { ... }` is deprecated", "`select: (prompt) -> { ... }` is deprecated")
    if isinstance(v, list):
        return [_router_select_deprecation(x, side) for x in v]
    if isinstance(v, dict):
        return {k: _router_select_deprecation(x, side) for k, x in v.items()}
    return v


def _drop_warnings(v, named, top=True):
    """v without the warnings whose text named accepts: a diagnostic, lint's
    whole answer when they were its only findings (the base's is null), and
    in --dry-run the block around them when it held nothing else."""
    if isinstance(v, list):
        hit = lambda x: (isinstance(x, str) and named(x)) or (
            isinstance(x, dict) and named(str(x.get("message") or x.get("Message") or "")))
        if not any(hit(x) for x in v):
            return [_drop_warnings(x, named, False) for x in v]
        out, hits, block = [], sum(map(hit, v)), False
        for i, x in enumerate(v):
            if hit(x):
                # The last of a JSON list: the one before it loses its comma,
                # and stream() then reads it as the string it is.
                if block and v[i + 1:i + 2] == ["  ],"] and isinstance(out[-1], str) and out[-1].endswith(","):
                    out[-1] = json.loads(out[-1][:-1])
                continue
            count = re.fullmatch(r"  lint \((\d+)\):", x) if isinstance(x, str) else None
            if count:
                if int(count[1]) > hits:
                    out.append("  lint (%d):" % (int(count[1]) - hits))
                continue
            if x == '  "warnings": [':
                block = not all(map(hit, v[i + 1:v.index("  ],", i)]))
                if not block:
                    continue
            if x == "  ]," and i and hit(v[i - 1]) and not block:
                continue
            out.append(_drop_warnings(x, named, False))
        return None if top and not out else out
    if isinstance(v, dict):
        return {k: _drop_warnings(x, named, False) for k, x in v.items()}
    return v


INTENDED = [
    ("lexer-error-position", _lexer_position),
    ("html-attribute-order", _html_attribute_order),
    ("router-body-expected", _router_body_expected),
    ("router-event", _router_event),
    ("time-reads-a-date", _time_reads_a_date),
    ("new-package-hint", _new_package_hint),
    ("agent-hook-deprecated", _agent_hook_deprecated),
    ("agent-body-expected", _agent_body_expected),
    ("agent-doc", _agent_doc),
    ("router-select-deprecation", _router_select_deprecation),
]

# Syntax the base does not have: (name, the parse error the base gives a source
# that uses it). The sources of this tree are written in the new syntax, so the
# base cannot read them and nothing it says about them compares. A key whose
# base output carries that error is reported under the name, like an INTENDED
# entry. Drop an entry once the base is a release that has the syntax.
NEW_SYNTAX = [
    # Added, "A router's select hook is written `on select(prompt) { ... }`".
    ("router-on-select", 'unexpected token "select" (expected ":" Expr)'),
    # Added, "Two types for strings that say what they hold: `path` and `url`".
    # Not a parse error: the base reads the name and does not know the type.
    ("type-path", 'unrecognized type "path'),
    ("type-path", 'unrecognized return type "path'),
    ("type-path", 'unrecognized type "{ file: path'),
    ("type-path", 'unrecognized type "{ repo: path'),
    ("type-date", 'unrecognized type "{ day: date'),
    # Added, "A number rounds: `n.floor()`, `n.ceil()`, `n.round()`". Not a
    # parse error either: the base's number has no method at all.
    ("number-rounds", 'number value has no method'),
    ("type-url", 'unrecognized type "url'),
    # Added, "An agent's hooks are written as event handlers".
    ("agent-on-hooks", 'unexpected token "before" (expected ":" Expr)'),
    ("agent-on-hooks", 'unexpected token "after" (expected ":" Expr)'),
    ("agent-on-hooks", 'unexpected token "system_prompt" (expected ":" Expr)'),
]


def new_syntax(base):
    """The NEW_SYNTAX entry whose parse error base (one key's whole output on
    the base side) carries, or None."""
    text = json.dumps(base, ensure_ascii=False, default=str)
    for name, error in NEW_SYNTAX:
        if json.dumps(error, ensure_ascii=False)[1:-1] in text:
            return name
    return None


# What the base's probe says of each source, by corpus path: the NEW_SYNTAX
# entry it carries. Such a source is one the base cannot read as written, so
# no key of it compares, whatever shape the failure takes further on (a test
# that fails, a schema left out). Filled by main() before anything is judged.
NEW_SOURCES = {}

# Sources written to show a behaviour this tree changes on purpose, which the
# base therefore runs differently with no error of its own to tell by: corpus
# path → the name they are reported under. Drop an entry once the base has
# the change.
CHANGED_SOURCES = {
    # Changed, "`int` is a whole number": the base takes 2.5 as an int, so
    # the sample's "is refused" cases fail there.
    "repo/sample/syntax/refined_strings/int.mh": "int-whole-number",
}


def new_source(key):
    """The NEW_SYNTAX entry of the source a key belongs to, or None. The key
    is a corpus path, or a directory of the corpus or of the repository, whose
    sources then all count."""
    if key in NEW_SOURCES:
        return NEW_SOURCES[key]
    d = key.rstrip("/") + "/"
    for f, name in NEW_SOURCES.items():
        if f.startswith(d) or f.startswith("repo/" + d):
            return name
    return None


# --- normalization -----------------------------------------------------------

UUID = re.compile(r"\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b")
HEX = re.compile(r"\b[0-9a-f]{32}\b")
TIME = re.compile(r"\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:?\d{2})?")
DUR = re.compile(r"\b\d+(\.\d+)?(ns|µs|us|ms|s|m|h)\b")
VOLATILE = {"ts", "ms", "elapsed_ms", "duration_ms", "started_at"}


class Normalizer:
    def __init__(self, roots):
        # longest first: a pass's root lies inside its pass directory
        self.roots = sorted(((str(p), tag) for p, tag in roots), key=lambda x: -len(x[0]))

    def text(self, s):
        for p, tag in self.roots:
            s = s.replace(p, tag)
        s = UUID.sub("<uuid>", s)
        s = HEX.sub("<id>", s)
        s = TIME.sub("<time>", s)
        return DUR.sub("<dur>", s)

    def json(self, v):
        if isinstance(v, dict):
            return {k: ("<v>" if k in VOLATILE else self.json(x)) for k, x in v.items()}
        if isinstance(v, list):
            return [self.json(x) for x in v]
        if isinstance(v, str):
            return self.text(v)
        return v

    def stream(self, text):
        out = []
        for line in text.splitlines():
            try:
                out.append(self.json(json.loads(line)))
            except ValueError:
                out.append(self.text(line))
        return out


def unordered(r):
    """r with its jsonl lines as a sorted multiset, "index" dropped: the order
    concurrent branches report in is not part of the contract."""
    if not isinstance(r, dict):
        return r
    out = dict(r)
    for k in ("stdout", "stderr"):
        lines = []
        for x in r.get(k) or []:
            if isinstance(x, dict):
                x = {a: b for a, b in x.items() if a != "index"}
            lines.append(json.dumps(x, sort_keys=True, ensure_ascii=False))
        out[k] = sorted(lines)
    return out


def judge(a, b, ordered=True, base=None):
    """"same", the name of the INTENDED or NEW_SYNTAX entry that explains the
    difference, or "differs". base is the key's whole output on the base side,
    when a is only one field of it."""
    if a == b or (not ordered and unordered(a) == unordered(b)):
        return "same"
    for name, rewrite in INTENDED:
        x, y = rewrite(a, "base"), rewrite(b, "head")
        if x == y or (not ordered and unordered(x) == unordered(y)):
            return name
    return new_syntax(a if base is None else base) or "differs"


def first_difference(a, b, path="$"):
    """The JSON path of the first place a and b differ, and both values."""
    if type(a) != type(b):
        return path, a, b
    if isinstance(a, dict):
        for k in sorted(set(a) | set(b)):
            if k not in a or k not in b:
                return "%s.%s" % (path, k), a.get(k, "<absent>"), b.get(k, "<absent>")
            if a[k] != b[k]:
                return first_difference(a[k], b[k], "%s.%s" % (path, k))
    if isinstance(a, list):
        for i, (x, y) in enumerate(zip(a, b)):
            if x != y:
                return first_difference(x, y, "%s[%d]" % (path, i))
        if len(a) != len(b):
            return "%s[%d:]" % (path, min(len(a), len(b))), a[len(b):], b[len(a):]
    return path, a, b


def short(v, n=400):
    s = json.dumps(v, ensure_ascii=False, sort_keys=True)
    return s if len(s) <= n else s[:n] + "…"


# --- build ---------------------------------------------------------------------

def run(cmd, **kw):
    p = subprocess.run(cmd, capture_output=True, text=True, **kw)
    if p.returncode != 0:
        sys.exit("regress: %s failed:\n%s%s" % (" ".join(map(str, cmd)), p.stdout, p.stderr))
    return p.stdout


def go_build(tree, out):
    env = dict(os.environ, CGO_ENABLED="0")
    out.mkdir(parents=True, exist_ok=True)
    for pkg, name in (("./cmd/mhl", "mhl"), ("./tools/regress/probe", "probe")):
        run(["go", "build", "-trimpath", "-ldflags", LDFLAGS, "-o", str(out / name), pkg], cwd=tree, env=env)


def build(base, work):
    """(base bin dir, head bin dir). The base is rebuilt only when its tag
    moved or the probe changed."""
    probe = (RUNTIME / "tools/regress/probe/main.go").read_bytes()
    commit = run(["git", "rev-parse", base + "^{commit}"], cwd=REPO).strip()
    stamp = "%s %s" % (commit, hashlib.sha256(probe).hexdigest())
    bdir = work / "base" / base
    old = (bdir / "stamp").read_text() if (bdir / "stamp").exists() else ""
    if old != stamp:
        shutil.rmtree(bdir, ignore_errors=True)
        (bdir / "tree").mkdir(parents=True)
        arch = subprocess.run(["git", "archive", commit, "src/mhl-runtime"], cwd=REPO, capture_output=True, check=True).stdout
        subprocess.run(["tar", "-x", "-C", str(bdir / "tree")], input=arch, check=True)
        tree = bdir / "tree/src/mhl-runtime"
        (tree / "tools/regress/probe").mkdir(parents=True, exist_ok=True)
        (tree / "tools/regress/probe/main.go").write_bytes(probe)
        go_build(tree, bdir / "bin")
        (bdir / "stamp").write_text(stamp)
    hdir = work / "head"
    go_build(RUNTIME, hdir / "bin")
    return bdir / "bin", hdir / "bin"


# --- corpus --------------------------------------------------------------------

CODE = re.compile(r'<code class="language-mhl"([^>]*)>([\s\S]*?)</code>')
ENTITIES = {"&lt;": "<", "&gt;": ">", "&quot;": '"', "&#39;": "'", "&amp;": "&"}


def unescape(s):
    s = re.sub(r"<[^>]+>", "", s)
    for k, v in ENTITIES.items():
        s = s.replace(k, v)
    return s


def git_files():
    out = run(["git", "ls-files", "-co", "--exclude-standard", "-z"], cwd=REPO)
    return [p for p in out.split("\0") if p]


def corpus(work, signatures):
    """Writes the corpus under <work>/corpus and returns (its .mh files,
    {file: env} for site examples that set data-env)."""
    root = work / "corpus"
    shutil.rmtree(root, ignore_errors=True)
    tracked = git_files()
    sources = [p for p in tracked if p.endswith((".mh", ".mhl")) and (REPO / p).is_file()]
    # each source with the tree around it: its prompts, schemas, imports
    dirs = sorted({str(Path(p).parent) for p in sources} | {"sample"})
    for p in tracked:
        if any(p.startswith(d + "/") for d in dirs) and (REPO / p).is_file():
            dest = root / "repo" / p
            dest.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(REPO / p, dest)
    for doc in sorted((REPO / "skills").glob("*/SKILL.md")) + sorted((REPO / "skills").glob("*/references/*.md")):
        label = str(doc.relative_to(REPO / "skills")).replace("/", "_").replace(".", "_")
        out, lines = None, []
        for n, line in enumerate(doc.read_text().splitlines(), 1):
            if out is None and line.strip() in ("```mh", "```mh-fragment"):
                out, lines = root / "blocks/skills" / label / ("L%04d.mh" % n), []
            elif out is not None and line.strip() == "```":
                out.parent.mkdir(parents=True, exist_ok=True)
                out.write_text("\n".join(lines) + "\n")
                out = None
            elif out is not None:
                lines.append(line)
    envs = {}
    for page in sorted((REPO / "docs/site").glob("*.html")):
        for n, m in enumerate(CODE.finditer(page.read_text())):
            attrs, src = m.group(1), unescape(m.group(2)) + "\n"
            name = re.search(r'data-example="([^"]+)"', attrs)
            dest = root / "blocks/site" / page.stem / (name.group(1) if name else "fragments/%03d.mh" % n)
            dest.parent.mkdir(parents=True, exist_ok=True)
            dest.write_text(src)
            env = re.search(r'data-env="([^"]*)"', attrs)
            if env and env.group(1).strip():
                envs[str(dest.relative_to(root))] = dict(kv.split("=", 1) for kv in env.group(1).split())
    generated(root, signatures)
    files = sorted(str(p.relative_to(root)) for p in root.rglob("*") if p.suffix in (".mh", ".mhl") and p.is_file())
    commit(root, work / "git-home")
    return files, envs


def commit(root, home):
    """Makes root a repository of its own, one commit of everything with a
    fixed author and date: the samples that call git then see the same
    repository, the same commit, in every pass, wherever the work directory
    lies."""
    home.mkdir(parents=True, exist_ok=True)
    who = {"PATH": "/usr/bin:/bin", "HOME": str(home), "GIT_CONFIG_NOSYSTEM": "1",
           "GIT_AUTHOR_NAME": "regress", "GIT_AUTHOR_EMAIL": "regress@example.invalid",
           "GIT_COMMITTER_NAME": "regress", "GIT_COMMITTER_EMAIL": "regress@example.invalid",
           "GIT_AUTHOR_DATE": "2000-01-01T00:00:00Z", "GIT_COMMITTER_DATE": "2000-01-01T00:00:00Z"}
    for cmd in (["init", "-q", "-b", "main"], ["add", "-A"], ["commit", "-q", "--no-verify", "-m", "corpus"]):
        run(["git", "-c", "commit.gpgsign=false", *cmd], cwd=root, env=who)


# --- GENERATED CASES ---------------------------------------------------------------
#
# The repository's programs exercise what their authors thought of. These add
# the corners: every operator between values of every kind, every value method
# and pure native operation the base's LSP catalogue lists, on edge-case
# receivers and arguments. Each expression logs its value, or the error it
# raises, so both are compared.

VALUES = ["0", "1", "-2.5", "7", '"a"', '""', '"10"', '" x "', "true", "false", "null",
          "[1, 2]", "[]", "{k: 1}", "{}"]
BINARY = ["+", "-", "*", "/", "%", "==", "!=", "<", "<=", ">", ">=", "&&", "||", "??"]
RECEIVERS = {
    "string": ['""', '" a b "', '"Hello, World"', '"ção ÄÖ 日本"', '"a,b,,c"', '"  "', '"x.y.z"', '"\\t line\\n"'],
    "array": ["[]", "[3, 1, 2, 1]", '["b", "a", "c"]', '[1, "x", null, true]', "[[1, 2], [3]]"],
    "object": ["{}", "{b: 2, a: 1}", '{nested: {k: [1, 2]}, s: "x"}'],
}
RECEIVERS["common"] = RECEIVERS["string"][:3] + RECEIVERS["array"][:3] + RECEIVERS["object"][:2] + ["0", "true", "null"]
HTML = 'html.parse("<div id=\\"a\\" class=\\"x y\\"><p title=\\"t\\">one &amp; two</p><p>3</p></div>")'
BY_NAME = {
    "node": [HTML], "element": [HTML + '.children[0]', "{}"],
    "layout": ['"2006-01-02"', '"RFC3339"'], "zone": ['"UTC"', '"America/Sao_Paulo"'],
    "attrs": ['{class: "x"}'], "tag": ['"p"', '"div"'],
}
BY_TYPE = {
    "string": ['""', '","', '"a"', '"b, c"', '"[a-z]+"'],
    "number": ["0", "1", "2", "-1", "1.5", "100"],
    "duration": ["1h", "90m", "0s"],
    "any": ["1", '"a"', "null", "[1, 2]"],
}
TIMES = ['"2024-01-02T03:04:05Z"', '"2024-02-29"', '"not a time"']
LAMBDAS = {1: ["(x) -> x", "(x) -> x == 1", "(x) -> [x, x]", '(x) -> "${x}"'],
           2: ["(acc, x) -> acc + x", "(acc, x) -> [acc, x]"]}


def split_top(s):
    """s split on its top-level commas."""
    out, depth, cur = [], 0, ""
    for ch in s:
        if ch in "([{":
            depth += 1
        elif ch in ")]}":
            depth -= 1
        if ch == "," and depth == 0:
            out.append(cur.strip())
            cur = ""
        else:
            cur += ch
    return out + [cur.strip()] if cur.strip() else out


def params(label):
    """[(name, type, optional)] of a catalogue label "name(p: T, q?: U) -> R"."""
    inside, depth = "", 0
    for i, ch in enumerate(label):
        if ch == "(":
            depth += 1
            if depth == 1:
                continue
        elif ch == ")":
            depth -= 1
            if depth == 0:
                break
        if depth >= 1:
            inside += ch
    out = []
    for p in split_top(inside):
        name, _, typ = p.partition(":")
        out.append((name.strip().rstrip("?"), typ.strip(), name.strip().endswith("?")))
    return out


def samples(fn, name, typ):
    if "->" in typ:
        inner = typ[typ.index("(") + 1: typ.index(")")]
        return LAMBDAS.get(len(split_top(inner)) or 1, LAMBDAS[1])
    if fn.startswith("time.") and typ == "string" and name not in BY_NAME:
        return TIMES
    return BY_NAME.get(name) or BY_TYPE.get(typ) or BY_TYPE["any"]


def arg_lists(fn, label, limit=12):
    """Argument lists for one callable: none, each prefix of its parameters
    with sample values (at most limit combinations), and one too many."""
    ps = params(label)
    out = [[]]
    for n in range(1, len(ps) + 1):
        combos = [[]]
        for name, typ, _ in ps[:n]:
            combos = [c + [v] for c in combos for v in samples(fn, name, typ)][:limit]
        out += combos
    if ps:
        out.append([samples(fn, *ps[0][:2])[0]] * (len(ps) + 1))
    return out


def catalogue(signatures):
    """{receiver kind: {method: label}} and {native op: label} from the
    LSP catalogue of a tree (internal/lsp/signatures.go)."""
    text = signatures.read_text()
    methods = {}
    for kind in ("common", "string", "array", "object"):
        m = re.search(r"var %sMethodSigs = map\[string\]sig\{(.*?)\n\}" % kind, text, re.S)
        methods[kind] = dict(re.findall(r'^\t"(\w+)":\s*\{\s*Label:\s*"((?:[^"\\]|\\.)*)"', m.group(1), re.M)) if m else {}
    natives = {"%s.%s" % (ns, op): label for ns, op, label in
               re.findall(r'"(json|time|html)\.(\w+)":\s*\{\s*Label:\s*"((?:[^"\\]|\\.)*)"', text)}
    natives.pop("time.now", None)
    natives.pop("time.sleep", None)
    return methods, natives


def program(name, exprs):
    lines = ["// generated by tools/regress/regress.py: " + name, "workflow Generated {", "    step Eval {"]
    for i, e in enumerate(exprs):
        lines.append('        try { log.info("%d " + json.stringify(%s)) } catch (e) { log.info("%d ! ${e}") }' % (i, e, i))
    return "\n".join(lines + ["    }", "}", ""])


def generated(root, signatures):
    """Writes the generated programs under <root>/blocks/generated."""
    dest = root / "blocks/generated"
    dest.mkdir(parents=True, exist_ok=True)
    ops = ["%s %s %s" % (a, op, b) for op in BINARY for a in VALUES for b in VALUES]
    ops += ["%s(%s)" % (op, v) for op in ("!", "-") for v in VALUES]
    ops += ['"v=${%s}"' % v for v in VALUES]
    ops += ["(%s)%s" % (v, t) for v in VALUES for t in ("[0]", "[-1]", '["k"]', ".k", "?.k")]
    (dest / "operators.mh").write_text(program("operators", ops))
    methods, natives = catalogue(signatures)
    for kind, sigs in sorted(methods.items()):
        exprs = []
        for method, label in sorted(sigs.items()):
            for r in RECEIVERS[kind]:
                exprs += ["%s.%s(%s)" % (r, method, ", ".join(a)) for a in arg_lists(method, label)]
        (dest / ("methods_%s.mh" % kind)).write_text(program("%s methods" % kind, exprs))
    exprs = []
    for fn, label in sorted(natives.items()):
        exprs += ["%s(%s)" % (fn, ", ".join(a)) for a in arg_lists(fn, label)]
    (dest / "natives.mh").write_text(program("json, time and html", exprs))


# --- probe and mutants -----------------------------------------------------------

def probe(binary, root, files, mode, home):
    env = {"PATH": "/usr/bin:/bin", "HOME": str(home), "LANG": "C.UTF-8",
           "MHL_PARSE_CACHE": "off", "MHL_EXTENSION_VERIFY_CACHE": "off"}
    if BUNDLED:
        env["MHL_BUNDLED_EXTENSIONS"] = BUNDLED
    p = subprocess.run([str(binary), "-mode", mode], input="\n".join(str(root / f) for f in files) + "\n",
                       capture_output=True, text=True, env=env, cwd=root)
    if p.returncode != 0:
        sys.exit("regress: %s probe failed:\n%s" % (binary, p.stderr[-4000:]))
    norm = Normalizer([(root, "<corpus>")])
    out = {}
    for line in p.stdout.splitlines():
        r = norm.json(json.loads(line))
        out[r.pop("file").replace("<corpus>/", "", 1)] = r
    return out


def mutants(root, files, work):
    """Broken versions of every distinct source, under <work>/mutants."""
    dest = work / "mutants"
    shutil.rmtree(dest, ignore_errors=True)
    dest.mkdir(parents=True)
    seen, out = set(), []
    for f in files:
        src = (root / f).read_text()
        h = hashlib.sha256(src.encode()).hexdigest()[:12]
        if h in seen or not src.strip():
            continue
        seen.add(h)
        lines = src.split("\n")
        mid = len(lines) // 2
        variants = {}
        for i in range(1, 6):
            variants["cut%d" % i] = src[: len(src) * i // 6]
        variants["unclosed"] = src[: src.rfind("}")] + src[src.rfind("}") + 1:] if "}" in src else src + "{"
        variants["extra-close"] = src + "\n}\n"
        variants["bad-char"] = "\n".join(lines[:mid] + ["  § " + (lines[mid] if mid < len(lines) else "")] + lines[mid + 1:])
        variants["swap-paren"] = src.replace("(", "[", 1)
        variants["no-quote"] = src.replace('"', "", 1)
        for k, v in variants.items():
            p = dest / ("%s_%s.mh" % (h, k))
            p.write_text(v)
            out.append(str(p.relative_to(work)))
    return out


def compare_probe(a, b, ordered=True):
    """{verdict: [(key, field, path, base, head)]} over two probe outputs."""
    res = {}
    for f in sorted(set(a) | set(b)):
        x, y = a.get(f, {}), b.get(f, {})
        for field in sorted(set(x) | set(y)):
            v = judge(x.get(field), y.get(field), ordered, base=x)
            if v == "differs":
                v = new_source(f) or v
            if v != "same":
                path, p, q = first_difference(x.get(field), y.get(field))
                res.setdefault(v, []).append((f, field, path, p, q))
    return res


# --- cli -------------------------------------------------------------------------

SAMPLE_VALUE = {"string": "exemplo", "number": "3", "bool": "true"}
MCP_SESSION = "\n".join(json.dumps(m) for m in [
    {"jsonrpc": "2.0", "id": 1, "method": "initialize",
     "params": {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "regress", "version": "0"}}},
    {"jsonrpc": "2.0", "method": "notifications/initialized"},
    {"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
    {"jsonrpc": "2.0", "id": 3, "method": "resources/list"},
]) + "\n"


def plan(probed, files, envs):
    """[(directory, [(key, argv tail, cwd-relative file, env)])]: every call of
    the cli stage, grouped by directory. A directory's calls run in order (its
    workflows may share files); directories run in parallel."""
    by_dir = {}
    for f in files:
        g = probed.get(f, {}).get("graph")
        d = str(Path(f).parent)
        env = envs.get(f, {})
        calls = by_dir.setdefault(d, [])
        name = Path(f).name
        calls.append(("%s::test" % f, ["test", name], env))
        for w in (g.get("workflows") or []) if isinstance(g, dict) else []:
            wf = w.get("name")
            if not wf:
                continue
            inputs = []
            for i in w.get("inputs") or []:
                if "default" not in i:
                    inputs += ["--input", "%s=%s" % (i.get("name"), SAMPLE_VALUE.get(i.get("type"), "exemplo"))]
            k = "%s::%s" % (f, wf)
            calls.append((k + "::dry-run", ["run", name, "--workflow", wf, "--dry-run", *inputs], env))
            calls.append((k + "::dry-run-json", ["run", name, "--workflow", wf, "--dry-run", "--format", "json", *inputs], env))
            calls.append((k + "::jsonl", ["run", name, "--workflow", wf, "--format", "jsonl", "--state-dir", "@a"], env))
            calls.append((k + "::jsonl-resume", ["?resume", "@a", "run", name, "--workflow", wf, "--format", "jsonl", "--state-dir", "@a", "--resume"], env))
            calls.append((k + "::json", ["run", name, "--workflow", wf, "--format", "json", "--state-dir", "@b"], env))
            calls.append((k + "::text", ["run", name, "--workflow", wf, "--state-dir", "@c"], env))
            calls.append((k + "::undeclared", ["run", name, "--workflow", wf, "--format", "json", "--input", "zz_undeclared=1", "--state-dir", "@d"], env))
            if inputs:
                calls.append((k + "::inputs-jsonl", ["run", name, "--workflow", wf, "--format", "jsonl", "--state-dir", "@e", *inputs], env))
                calls.append((k + "::inputs-resume", ["?resume", "@e", "run", name, "--workflow", wf, "--format", "jsonl", "--state-dir", "@e", "--resume"], env))
                calls.append((k + "::inputs-json", ["run", name, "--workflow", wf, "--format", "json", "--state-dir", "@f", *inputs], env))
    for d, calls in by_dir.items():
        calls.append(("%s/::serve-mcp" % d, ["?stdin", "serve", "mcp", "."], {}))
    groups = sorted(by_dir.items())
    sample = "repo/sample"
    groups.append((".", [
        ("sample::lint", ["lint", sample], {}),
        ("sample/syntax::test", ["test", sample + "/syntax"], {}),
        ("sample/features::test", ["test", sample + "/features", "--env-file", sample + "/features/env/sample.env"], {}),
        ("sample/features/evals::eval", ["eval", sample + "/features/evals"], {}),
    ]))
    return groups


class Pass:
    """One run of the whole cli plan with one binary, in its own tree."""

    def __init__(self, name, binary, work, cache, jobs):
        self.name, self.binary, self.jobs = name, binary, jobs
        self.dir = work / "runs" / name
        self.root = self.dir / "root"
        self.cache = cache  # "off", or the parse cache directory
        self.norm = Normalizer([(self.root, "<root>"), (self.dir, "<pass>"), (binary.parent, "<bin>")])
        self.seconds = 0

    def prepare(self, corpus_root):
        shutil.rmtree(self.dir, ignore_errors=True)
        shutil.copytree(corpus_root, self.root, symlinks=True)
        for sub in ("state", "home", "tmp"):
            (self.dir / sub).mkdir(parents=True)
        if self.cache != "off":
            Path(self.cache).mkdir(parents=True)

    def env(self, extra):
        env = {"PATH": "/usr/bin:/bin:/usr/sbin:/sbin", "HOME": str(self.dir / "home"),
               "TMPDIR": str(self.dir / "tmp"), "LANG": "C.UTF-8",
               "MHL_EXTENSION_VERIFY_CACHE": "off", "MHL_PARSE_CACHE": str(self.cache)}
        if BUNDLED:
            env["MHL_BUNDLED_EXTENSIONS"] = BUNDLED
        env.update(extra)
        return env

    def call(self, d, key, argv, extra, results, state="state"):
        """The normalized outcome of one call, or None for a resume of a run
        that did not pause."""
        stdin = subprocess.DEVNULL
        if argv[0] == "?resume":
            # only after a run that paused, into the state it left
            run_key = key.rsplit("::", 1)[0] + ("::jsonl" if argv[1] == "@a" else "::inputs-jsonl")
            last = (results.get(run_key) or {}).get("stdout") or [None]
            if not (isinstance(last[-1], dict) and last[-1].get("paused")):
                return None
            argv = argv[2:]
        elif argv[0] == "?stdin":
            stdin, argv = MCP_SESSION, argv[1:]
        where = self.dir / state / re.sub(r"[^A-Za-z0-9._-]+", "_", key.rsplit("::", 1)[0])
        argv = [str(where / a[1:]) if a.startswith("@") else a for a in argv]
        try:
            p = subprocess.run([str(self.binary), *argv], capture_output=True, text=True, env=self.env(extra),
                               cwd=self.root / d, timeout=TIMEOUT,
                               input=stdin if isinstance(stdin, str) else None,
                               stdin=None if isinstance(stdin, str) else stdin)
            return {"exit": p.returncode, "stdout": self.norm.stream(p.stdout), "stderr": self.norm.stream(p.stderr)}
        except subprocess.TimeoutExpired:
            return {"exit": "timeout"}

    def sequence(self, d, calls, state="state"):
        out = {}
        for key, argv, extra in calls:
            r = self.call(d, key, argv, extra, out, state)
            if r is not None:
                out[key] = r
        return out

    def run(self, groups):
        # the last group runs over whole directories the others run in: after them
        start, results = time.time(), {}
        with concurrent.futures.ThreadPoolExecutor(self.jobs) as pool:
            for out in pool.map(lambda g: self.sequence(*g), groups[:-1]):
                results.update(out)
        results.update(self.sequence(*groups[-1]))
        self.seconds = time.time() - start
        return results

    def prime(self, files):
        """Fills the parse cache with every file of the corpus and its imports
        (a dry run parses both), so the pass that follows reads them all."""
        def one(f):
            subprocess.run([str(self.binary), "run", Path(f).name, "--dry-run"], capture_output=True,
                           env=self.env({}), cwd=self.root / Path(f).parent, timeout=TIMEOUT, stdin=subprocess.DEVNULL)
        with concurrent.futures.ThreadPoolExecutor(self.jobs * 2) as pool:
            list(pool.map(one, files))


def records(cache):
    return {p.name: p.stat().st_mtime_ns for p in Path(cache).glob("*.json")} if Path(cache).is_dir() else {}


def calls_by_key(groups):
    """key → (directory, the calls to repeat it): itself, after the run it
    resumes for a resume."""
    out = {}
    for d, calls in groups:
        for i, (key, argv, extra) in enumerate(calls):
            seq = [(key, argv, extra)]
            if argv[0] == "?resume":
                run_key = key.rsplit("::", 1)[0] + ("::jsonl" if argv[1] == "@a" else "::inputs-jsonl")
                seq = [c for c in calls[:i] if c[0] == run_key] + seq
            out[key] = (d, seq)
    return out


def cli(base_bin, head_bin, work, probed, files, envs, jobs):
    """Every pass's results by key, and what the parse cache did."""
    groups = plan(probed, files, envs)
    print("cli: %d calls per pass, 5 passes side by side, %d jobs each" % (sum(len(c) for _, c in groups), jobs), flush=True)
    corpus_root = work / "corpus"
    runs = work / "runs"
    passes = [
        Pass("base", base_bin / "mhl", work, "off", jobs),
        Pass("base-again", base_bin / "mhl", work, "off", jobs),
        Pass("head-off", head_bin / "mhl", work, "off", jobs),
        Pass("head-cold", head_bin / "mhl", work, runs / "head-cold" / "parse-cache", jobs),
        Pass("head-warm", head_bin / "mhl", work, runs / "head-warm" / "parse-cache", jobs),
    ]
    for p in passes:
        p.prepare(corpus_root)
    warm = passes[-1]
    warm.prime(files)
    primed = records(warm.cache)
    # side by side, so that what depends on the clock sees about the same time
    with concurrent.futures.ThreadPoolExecutor(len(passes)) as pool:
        results = dict(zip((p.name for p in passes), pool.map(lambda p: p.run(groups), passes)))
    after = records(warm.cache)
    print("cli: pass seconds %s" % {p.name: round(p.seconds) for p in passes}, flush=True)
    cache = {"primed": len(primed), "cold": len(records(passes[3].cache)),
             "rewritten": sorted(k for k in primed if after.get(k) != primed[k]),
             "new": sorted(k for k in after if k not in primed)}
    return passes, results, cache, calls_by_key(groups)


def instability(a, b):
    """None when two runs of the same binary agree; else the lines that
    differ, {stream: [index]}, or "all" when even their shape differs."""
    if judge(a, b, ordered=False) == "same":
        return None
    if not (isinstance(a, dict) and isinstance(b, dict)) or a.get("exit") != b.get("exit"):
        return "all"
    mask = {}
    for s in ("stdout", "stderr"):
        x, y = a.get(s) or [], b.get(s) or []
        if len(x) != len(y):
            return "all"
        mask[s] = [i for i, (p, q) in enumerate(zip(x, y)) if p != q]
    return mask


def masked(r, mask):
    if mask in (None, "all") or not isinstance(r, dict):
        return r
    out = dict(r)
    for s, idx in mask.items():
        lines = list(r.get(s) or [])
        for i in idx:
            if i < len(lines):
                lines[i] = "<unstable>"
        out[s] = lines
    return out


CONFIRM = 25  # differences rerun per head pass: past that the suite fails anyway


def compare_cli(passes, results, by_key):
    """(the masks of the keys unstable in base, {verdict: [...]}).

    A difference from the base that survives the masks is run again twice on
    both sides at once: it counts only if it shows every time, else it is
    "flaky". A key whose very shape differed between the two base passes is
    the same if the head agrees with either, or with the base in one of three
    side-by-side reruns; else it is flaky, never a failure."""
    base, again = results["base"], results["base-again"]
    masks = {k: instability(base.get(k), again.get(k)) for k in set(base) | set(again)}
    named = {p.name: p for p in passes}
    verdicts = {}
    for name in ("head-off", "head-cold", "head-warm"):
        head, rerun = results[name], 0
        for k in sorted(set(base) | set(head)):
            m = masks.get(k)
            a, b = masked(base.get(k), m), masked(head.get(k), m)
            if m == "all":
                if "differs" not in (judge(base.get(k), head.get(k), False), judge(again.get(k), head.get(k), False)):
                    continue
                v = "flaky" if k in by_key and not agrees(named["base"], named[name], k, by_key[k]) else "same"
                a, b = base.get(k), head.get(k)
            else:
                v = judge(a, b, ordered=False, base=base.get(k))
                if v == "differs":
                    v = new_source(k.split("::")[0]) or v
                if v == "differs" and k in by_key and rerun < CONFIRM:
                    rerun += 1
                    if not reproduces(named["base"], named[name], k, by_key[k], m):
                        v = "flaky"
            if v != "same":
                path, p, q = first_difference(a, b)
                verdicts.setdefault(v, []).append(("base vs " + name, k, path, p, q))
    return masks, verdicts


def side_by_side(a, b, key, spec, state):
    d, seq = spec
    with concurrent.futures.ThreadPoolExecutor(2) as pool:
        x, y = pool.map(lambda p: p.sequence(d, seq, state).get(key), (a, b))
    return x, y


def reproduces(a, b, key, spec, mask, times=2):
    """Whether key differs again in each of `times` side-by-side reruns."""
    for n in range(times):
        x, y = side_by_side(a, b, key, spec, "confirm-%d" % n)
        if judge(masked(x, mask), masked(y, mask), ordered=False) != "differs":
            return False
    return True


def agrees(a, b, key, spec, times=3):
    """Whether key agrees in one of `times` side-by-side reruns."""
    for n in range(times):
        x, y = side_by_side(a, b, key, spec, "agree-%d" % n)
        if judge(x, y, ordered=False) != "differs":
            return True
    return False


# --- main ------------------------------------------------------------------------

BUNDLED = ""


def report(title, verdicts, limit):
    print("%s:" % title)
    bad = 0
    for v in sorted(verdicts):
        items = verdicts[v]
        if v == "differs":
            bad += len(items)
            print("  DIFFERS %d" % len(items))
            for it in items[:limit]:
                print("    %s  [%s] at %s\n      base: %s\n      head: %s" % (it[0], it[1], it[2], short(it[3]), short(it[4])))
            if len(items) > limit:
                print("    … %d more in report.json" % (len(items) - limit))
        elif v == "flaky":
            print("  flaky %d (did not show again when rerun; not a failure)" % len(items))
            for it in items[:limit]:
                print("    %s  [%s] at %s" % (it[0], it[1], it[2]))
        else:
            print("  intended (%s): %d" % (v, len(items)))
    if not verdicts:
        print("  no difference")
    return bad


def main():
    global BUNDLED, WORK
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--base", help="the release to compare with (default: the latest v* tag before HEAD)")
    ap.add_argument("--work", default=str(RUNTIME / "dist/regress"))
    ap.add_argument("--bundled", default=os.environ.get("MHL_BUNDLED_EXTENSIONS", ""),
                    help="MHL_BUNDLED_EXTENSIONS for both sides (make regress: dist/official-extensions)")
    ap.add_argument("--stages", default="probe,mutants,cli")
    ap.add_argument("-j", "--jobs", type=int, default=max(2, (os.cpu_count() or 4) // 4))
    ap.add_argument("--show", type=int, default=15, help="differences shown per stage")
    args = ap.parse_args()
    BUNDLED = args.bundled
    WORK = Path(args.work).resolve()
    base = args.base or run(["git", "describe", "--tags", "--abbrev=0", "--match", "v[0-9]*.[0-9]*.[0-9]*"], cwd=REPO).strip()
    work = Path(args.work).resolve()
    stages = set(args.stages.split(","))
    start = time.time()

    print("regress: %s against this tree (%s)" % (base, work), flush=True)
    base_bin, head_bin = build(base, work)
    files, envs = corpus(work, base_bin.parent / "tree/src/mhl-runtime/internal/lsp/signatures.go")
    root = work / "corpus"
    gen = [f for f in files if f.startswith("blocks/generated/")]
    print("corpus: %d programs (%d from git, %d skill blocks, %d site blocks, %d generated with %d expressions)" % (
        len(files), sum(f.startswith("repo/") for f in files),
        sum(f.startswith("blocks/skills/") for f in files), sum(f.startswith("blocks/site/") for f in files),
        len(gen), sum((root / f).read_text().count("try {") for f in gen)), flush=True)

    rep, bad = {"base": base, "corpus": len(files)}, 0
    probed = probe(base_bin / "probe", root, files, "full", work / "probe-home")
    for f in gen:
        if "error" in probed.get(f, {}):
            sys.exit("regress: generated %s does not parse: %s" % (f, probed[f]["error"]))
    NEW_SOURCES.update(CHANGED_SOURCES)
    for f, r in probed.items():
        name = new_syntax(r)
        if name:
            NEW_SOURCES[f] = name
    if "probe" in stages:
        head = probe(head_bin / "probe", root, files, "full", work / "probe-home")
        parsed = sum("ast" in r for r in probed.values())
        names = sum(len([k for k in (r.get("pipelines") or {}) if k != "imports"]) for r in probed.values())
        print("probe: %d programs, %d parse, %d pipeline names" % (len(probed), parsed, names))
        v = compare_probe(probed, head)
        rep["probe"] = v
        bad += report("probe", v, args.show)
    if "mutants" in stages:
        ms = mutants(root, files, work)
        a = probe(base_bin / "probe", work, ms, "parse", work / "probe-home")
        b = probe(head_bin / "probe", work, ms, "parse", work / "probe-home")
        print("mutants: %d broken sources, %d of them still parse" % (len(ms), sum("ast" in r for r in a.values())))
        v = compare_probe(a, b)
        rep["mutants"] = v
        bad += report("mutants", v, args.show)
    if "cli" in stages:
        passes, results, cache, by_key = cli(base_bin, head_bin, work, probed, files, envs, args.jobs)
        masks, v = compare_cli(passes, results, by_key)
        skipped = sorted(k for k, m in masks.items() if m == "all")
        outcomes = {}
        for k, r in results["base"].items():
            kind, e = k.rsplit("::", 1)[1], r.get("exit")
            o = outcomes.setdefault(kind, {})
            label = "ok" if e == 0 else "timeout" if e == "timeout" else "failed"
            o[label] = o.get(label, 0) + 1
        print("cli: base outcomes %s" % json.dumps(outcomes, sort_keys=True))
        partly = sorted(k for k, m in masks.items() if m and m != "all")
        print("cli: unstable between two base passes: %d keys with some lines masked, %d judged on rerun%s" % (
            len(partly), len(skipped), (" (" + ", ".join(skipped[:8]) + (" …" if len(skipped) > 8 else "") + ")") if skipped else ""))
        print("cli: parse cache: %d records primed, %d rewritten by head-warm, %d new (files written by the runs); head-cold wrote %d" % (
            cache["primed"], len(cache["rewritten"]), len(cache["new"]), cache["cold"]))
        if not cache["primed"] or not cache["cold"] or cache["rewritten"]:
            v.setdefault("differs", []).append(("head-warm", "parse cache", "records", cache["primed"], cache["rewritten"][:10]))
        rep["cli"] = {"skipped": skipped, "masks": {k: m for k, m in masks.items() if m}, "verdicts": v, "cache": cache}
        bad += report("cli", v, args.show)

    (work / "report.json").write_text(json.dumps(rep, ensure_ascii=False, indent=1, default=str))
    print("regress: %s in %ds; report: %s" % ("FAILED, %d difference(s)" % bad if bad else "ok", time.time() - start, work / "report.json"))
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
