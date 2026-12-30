#!/usr/bin/env python3
"""Write each package's THIRD_PARTY_NOTICES.md: the license of everything its
release binaries link, for every platform of the Makefile's DIST_OSARCH.

    third_party_notices.py            # (re)write the files
    third_party_notices.py --check    # fail if one is out of date

Go packages: the modules `go list -deps` finds, with the license files between
each imported package and its module's root. Rust packages: the normal
dependencies `cargo metadata` resolves, procedural macros aside (they run at
build time). scripts/licenses/ holds the texts no dependency ships: the
toolchains' and those of LICENSE_FILES. A dependency without a license text is
an error. Uses only the standard library; go and cargo download what they lack.
"""

import argparse
from concurrent.futures import ThreadPoolExecutor
import json
import os
from pathlib import Path
import re
import subprocess
import sys

from package_release import ROOT, make_list

TEXTS = Path(__file__).resolve().parent / "licenses"
LICENSE = re.compile(r"(licen[cs]e|copying|unlicense|notice|patents|copyright)([-._].*)?", re.I)
# The Rust packages' Makefile maps each platform to these targets.
TRIPLES = {
    "linux/amd64": "x86_64-unknown-linux-musl",
    "linux/arm64": "aarch64-unknown-linux-musl",
    "darwin/amd64": "x86_64-apple-darwin",
    "darwin/arm64": "aarch64-apple-darwin",
    "windows/amd64": "x86_64-pc-windows-gnu",
    "windows/arm64": "aarch64-pc-windows-gnullvm",
}
# Crates published without their license file, whose text is in scripts/licenses/.
LICENSE_FILES = {"sqlite-vec": "sqlite-vec.txt"}
# What the toolchains link besides the dependencies: (name, version, source, text).
GO_RUNTIME = [("Go standard library and runtime", "", "https://go.dev", "go.txt")]
RUST_RUNTIME = [
    ("Rust standard library", "", "https://github.com/rust-lang/rust", "rust.txt"),
    ("musl (Linux binaries)", "", "https://musl.libc.org", "musl.txt"),
    ("mingw-w64 runtime (Windows binaries)", "", "https://www.mingw-w64.org", "mingw-w64.txt"),
    ("Zig compiler runtime", "", "https://ziglang.org", "zig.txt"),
]


def read(path):
    return path.read_text(encoding="utf-8", errors="replace").replace("\r\n", "\n").strip()


def license_texts(directory):
    return {p.name: read(p) for p in sorted(directory.iterdir()) if p.is_file() and LICENSE.fullmatch(p.name)}


def json_stream(text):
    decoder, at = json.JSONDecoder(), 0
    while at < len(text):
        value, at = decoder.raw_decode(text, at)
        yield value
        while at < len(text) and text[at].isspace():
            at += 1


def go_dependencies(source, platforms):
    """{(module, version): (url, {file: text})} linked for any of platforms."""
    found = {}
    for platform in platforms:
        goos, goarch = platform.split("/")
        env = dict(os.environ, GOOS=goos, GOARCH=goarch, CGO_ENABLED="0", GOFLAGS="-mod=readonly")
        listed = subprocess.run(["go", "list", "-deps", "-json=Dir,Module", "./src"], cwd=source, env=env,
                                check=True, stdout=subprocess.PIPE, text=True).stdout
        for package in json_stream(listed):
            module = package.get("Module")
            if not module or module.get("Main"):
                continue
            actual = module.get("Replace") or module
            _, texts = found.setdefault((module["Path"], actual.get("Version", "")),
                                        (f"https://pkg.go.dev/{module['Path']}", {}))
            root, directory = Path(actual["Dir"]), Path(package["Dir"])
            while True:
                for name, text in license_texts(directory).items():
                    texts[str((directory / name).relative_to(root))] = text
                if directory == root:
                    break
                directory = directory.parent
    return found


def rust_dependencies(source, platforms):
    found = {}
    for platform in platforms:
        meta = json.loads(subprocess.run(
            ["cargo", "metadata", "--format-version", "1", "--locked", "--filter-platform", TRIPLES[platform]],
            cwd=source, check=True, stdout=subprocess.PIPE, text=True).stdout)
        crates = {p["id"]: p for p in meta["packages"]}
        nodes = {n["id"]: n for n in meta["resolve"]["nodes"]}
        root = meta["resolve"]["root"]
        seen, todo = {root}, [root]
        while todo:
            for dep in nodes[todo.pop()]["deps"]:
                crate = crates[dep["pkg"]]
                macro = any("proc-macro" in t["kind"] for t in crate["targets"])
                if dep["pkg"] in seen or macro or not any(k["kind"] is None for k in dep["dep_kinds"]):
                    continue
                seen.add(dep["pkg"])
                todo.append(dep["pkg"])
        for crate in (crates[i] for i in seen - {root}):
            texts = license_texts(Path(crate["manifest_path"]).parent)
            if not texts and crate["name"] in LICENSE_FILES:
                texts = {"LICENSE": read(TEXTS / LICENSE_FILES[crate["name"]])}
            found[(crate["name"], crate["version"])] = (crate.get("repository") or "", texts)
    return found


def fence(text):
    ticks = "`" * max([3] + [len(run) + 1 for run in re.findall("`+", text)])
    return f"{ticks}text\n{text}\n{ticks}"


def render(package, runtime, dependencies):
    rows = [(name, version, url, {"license": read(TEXTS / file)}) for name, version, url, file in runtime]
    rows += [(name, version, url, texts) for (name, version), (url, texts) in sorted(dependencies.items())]
    bare = [f"{name} {version}" for name, version, _, texts in rows if not texts]
    if bare:
        raise ValueError(f"{package}: no license text for {', '.join(bare)}; add it to LICENSE_FILES")
    used = {}  # text -> who it covers; each distinct text is printed once
    for name, version, _, texts in rows:
        for file, text in texts.items():
            used.setdefault(text, []).append(f"{name} {version}".strip() + f" ({file})")
    lines = [
        "# Third-party notices", "",
        f"The binaries of `{package}` link the third-party code below. The package's own code is under",
        "the MIT license in LICENSE.md. Generated by `scripts/third_party_notices.py`; do not edit.", "",
        "| Component | Version | Source |", "| --- | --- | --- |",
        *(f"| {name} | {version} | {url} |" for name, version, url, _ in rows), "",
    ]
    if any(name == "libsqlite3-sys" for name, *_ in rows):
        lines += ["SQLite itself, compiled in by `libsqlite3-sys`, is in the public domain.", ""]
    lines += ["## License texts", ""]
    for text, users in used.items():
        lines += [f"Covers: {', '.join(users)}", "", fence(text), ""]
    return "\n".join(lines).rstrip("\n") + "\n"


def notices(package, platforms):
    source = ROOT / package
    if (source / "Cargo.toml").exists():
        return render(package, RUST_RUNTIME, rust_dependencies(source, platforms))
    return render(package, GO_RUNTIME, go_dependencies(source, platforms))


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--check", action="store_true")
    args = parser.parse_args()
    platforms, names = make_list("platforms"), make_list("list")
    with ThreadPoolExecutor(4) as pool:
        written = dict(zip(names, pool.map(lambda name: notices(name, platforms), names)))
    stale = []
    for name, text in written.items():
        path = ROOT / name / "THIRD_PARTY_NOTICES.md"
        if path.exists() and path.read_text(encoding="utf-8") == text:
            continue
        stale.append(name)
        if not args.check:
            path.write_text(text, encoding="utf-8")
    if args.check and stale:
        sys.exit(f"THIRD_PARTY_NOTICES.md out of date: {', '.join(stale)}; run make notices")
    print(f"{len(names)} packages, {len(stale)} rewritten")


if __name__ == "__main__":
    main()
