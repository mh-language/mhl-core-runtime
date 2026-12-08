#!/usr/bin/env python3
"""Publishes benchmark runs to the docs site.

    .venv/bin/python publish.py runs/A [runs/B …] --site ../docs/site [--dry-run] [--strip-mhl-path]
                                [--page-run A]

For each run, into <site>/benchmarks/<run-id>/: manifest.json, results.jsonl, MASSIVE-LICENSE.txt
(from this directory) and freshly generated report.html (pt) and report-en.html. Before writing
anything, every run is checked for what must never be published: the manifest's mhl_path or any
other absolute path, AWS account ids, EC2 instance ids, ip- hostnames, private IPv4 addresses and
Google API keys — in the manifest, in results.jsonl and in the generated pages. A run that fails
is not scrubbed silently: the script lists the offending fields and publishes nothing.
--strip-mhl-path drops only environment.mhl_path (schema 2 manifests recorded it).

Then, only when a page has both <!-- benchmark:begin --> and <!-- benchmark:end -->, what lies
between them is replaced by one run's <section> fragments (report.py --site): Portuguese into
benchmark.html, English into benchmark-en.html. The run is --page-run, by default the first one.
Without the markers the page is left alone.
"""
import argparse
import json
from pathlib import Path
import re
import sys

import report

ROOT = Path(__file__).resolve().parent
LICENSE = ROOT / "MASSIVE-LICENSE.txt"
BEGIN, END = "<!-- benchmark:begin -->", "<!-- benchmark:end -->"
PAGES = {"pt": "benchmark.html", "en": "benchmark-en.html"}

PRIVATE = (
    ("caminho absoluto", re.compile(r"/(?:Users|home|root|tmp|private)/[^\s\"'<>]*")),
    ("id de conta AWS", re.compile(r"(?<![\w-])\d{12}(?![\w-])")),
    ("id de instância EC2", re.compile(r"\bi-[0-9a-f]{8,17}\b")),
    ("hostname ip- do EC2", re.compile(r"\bip-\d{1,3}-\d{1,3}-\d{1,3}-\d{1,3}\b")),
    ("IPv4 privado", re.compile(r"(?<![\d.])(?:10\.\d{1,3}|172\.(?:1[6-9]|2\d|3[01])|192\.168)\.\d{1,3}\.\d{1,3}"
                                r"(?![\d.])")),
    ("chave de API do Google", re.compile(r"AIza[0-9A-Za-z_\-]{20,}")),
)


class Refused(Exception):
    """A run that must not be published, with every reason."""

    def __init__(self, run, problems):
        super().__init__(f"{run}: {len(problems)} problema(s)")
        self.run, self.problems = run, problems


def masked(kind: str, found: str) -> str:
    """Paths are shown whole (they are what to fix); identifiers and keys only in part."""
    if kind == "caminho absoluto":
        return found
    return found[:4] + "…" + (found[-2:] if len(found) > 8 else "")


def scan_text(value: str, where: str) -> list[str]:
    return [f"{where}: {kind} ({masked(kind, match.group(0))})"
            for kind, pattern in PRIVATE for match in [pattern.search(value)] if match]


def scan(value, where: str = "") -> list[str]:
    """Every field of a JSON value (dicts, lists, strings, numbers) that holds something private."""
    found = []
    if isinstance(value, dict):
        for key, item in value.items():
            path = f"{where}.{key}" if where else str(key)
            if key == "mhl_path":
                found.append(f"{path}: caminho absoluto do binário mhl (use --strip-mhl-path)")
                continue
            found += scan_text(str(key), f"{path} (chave)")
            found += scan(item, path)
    elif isinstance(value, list):
        for index, item in enumerate(value):
            found += scan(item, f"{where}[{index}]")
    elif isinstance(value, (str, int)) and not isinstance(value, bool):
        found += scan_text(str(value), where)
    return found


def check_manifest(manifest: dict, strip_mhl_path: bool = False) -> tuple[dict, list[str], bool]:
    """(manifest to publish, problems, whether it changed). Only environment.mhl_path is ever removed."""
    changed = False
    environment = manifest.get("environment")
    if strip_mhl_path and isinstance(environment, dict) and "mhl_path" in environment:
        manifest = {**manifest, "environment": {k: v for k, v in environment.items() if k != "mhl_path"}}
        changed = True
    return manifest, [f"manifest.json: {problem}" for problem in scan(manifest)], changed


def check_results(path: Path) -> list[str]:
    problems = []
    if not path.exists():
        return problems
    for number, line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        if line.strip():
            problems += scan(json.loads(line), f"results.jsonl:{number}")
    return problems


def prepare(run: Path, strip_mhl_path: bool) -> dict:
    """Everything one run publishes, checked; raises Refused with all the reasons."""
    manifest = json.loads((run / "manifest.json").read_text(encoding="utf-8"))
    manifest, problems, changed = check_manifest(manifest, strip_mhl_path)
    problems += check_results(run / "results.jsonl")
    if problems:
        raise Refused(run, problems)
    run_id = report.Analysis(run).run_id
    files = {"manifest.json": (json.dumps(manifest, ensure_ascii=False, indent=2) + "\n").encode()
             if changed else (run / "manifest.json").read_bytes(),
             "results.jsonl": (run / "results.jsonl").read_bytes(),
             "MASSIVE-LICENSE.txt": LICENSE.read_bytes()}
    fragments = {}
    for lang in report.LANGS:
        page = report.build(run, lang)
        fragments[lang] = report.build(run, lang, site=True)
        problems += scan_text(page, report.page_name(lang)) + scan_text(fragments[lang], f"site-{lang}")
        files[report.page_name(lang)] = page.encode()
    if problems:
        raise Refused(run, problems)
    return {"run": run, "run_id": run_id, "files": files, "fragments": fragments}


def splice(page: str, fragment: str) -> str | None:
    """The page with the fragment between its markers, or None when it hasn't exactly one pair."""
    if page.count(BEGIN) != 1 or page.count(END) != 1:
        return None
    start, end = page.index(BEGIN) + len(BEGIN), page.index(END)
    if start > end:
        return None
    return page[:start] + "\n" + fragment.strip() + "\n" + page[end:]


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description="Publica rodadas do benchmark em docs/site/benchmarks/<rodada>/.")
    parser.add_argument("runs", nargs="+", help="diretórios das rodadas (ou nomes em runs/)")
    parser.add_argument("--site", type=Path, required=True, help="o diretório docs/site")
    parser.add_argument("--dry-run", action="store_true", help="confere e mostra o que faria, sem gravar nada")
    parser.add_argument("--strip-mhl-path", action="store_true",
                        help="remove environment.mhl_path do manifest publicado (rodadas schema 2)")
    parser.add_argument("--page-run", help="a rodada cujas seções vão para benchmark.html (padrão: a primeira)")
    args = parser.parse_args(argv)
    site = args.site.resolve()
    if not site.is_dir():
        parser.error(f"--site não é um diretório: {args.site}")
    runs = [report.resolve_run(name) for name in args.runs]
    missing = [str(run) for run in runs if not (run / "manifest.json").exists()]
    if missing:
        parser.error("sem manifest.json: " + ", ".join(missing))

    plans, refused = [], []
    for run in runs:
        try:
            plans.append(prepare(run, args.strip_mhl_path))
        except Refused as error:
            refused.append(error)
    if refused:
        for error in refused:
            print(f"recusado: {error.run} — nada foi publicado. Campos com dados que não podem ser publicados:",
                  file=sys.stderr)
            for problem in error.problems:
                print(f"  {problem}", file=sys.stderr)
        return 1

    prefix = "[dry-run] " if args.dry_run else ""
    for plan in plans:
        target = site / "benchmarks" / plan["run_id"]
        for name, data in plan["files"].items():
            print(f"{prefix}{target / name} ({len(data):,} bytes)")
            if not args.dry_run:
                target.mkdir(parents=True, exist_ok=True)
                (target / name).write_bytes(data)

    chosen = plans[0]
    if args.page_run:
        matches = [p for p in plans if p["run_id"] == args.page_run or str(p["run"]) == args.page_run
                   or p["run"].name == args.page_run]
        if not matches:
            parser.error(f"--page-run {args.page_run} não é uma das rodadas publicadas")
        chosen = matches[0]
    for lang, name in PAGES.items():
        page_path = site / name
        if not page_path.exists():
            print(f"aviso: {page_path} não existe; página não atualizada", file=sys.stderr)
            continue
        updated = splice(page_path.read_text(encoding="utf-8"), chosen["fragments"][lang])
        if updated is None:
            print(f"aviso: {page_path} não tem um par de marcadores {BEGIN} … {END}; página não atualizada",
                  file=sys.stderr)
            continue
        print(f"{prefix}{page_path}: seções de {chosen['run_id']} ({lang}) entre os marcadores")
        if not args.dry_run:
            page_path.write_text(updated, encoding="utf-8")
    return 0


if __name__ == "__main__":
    sys.exit(main())
