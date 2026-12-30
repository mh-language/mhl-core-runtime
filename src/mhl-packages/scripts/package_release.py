#!/usr/bin/env python3
"""Validate official archives, record a bundle, and smoke-test its HTTP assets.

Uses only the Python standard library. The Makefile owns the package/platform
lists; extension.mh owns package metadata. Only the official manifests' literal
metadata fields are read here; mhl validates their full syntax during installation.

A bundle is tagged packages-vX.Y.Z in the mhl monorepo (the language owns vX.Y.Z,
the VS Code extension extensions-vX.Y.Z, the studio studio-vX.Y.Z); its
CHANGELOG.md section becomes the release notes.
"""

import argparse
import functools
import hashlib
import http.server
import json
import os
from pathlib import Path
import re
import subprocess
import tarfile
import threading


ROOT = Path(__file__).resolve().parents[1]
TAG_PREFIX = "packages-v"
SEMVER = re.compile(
    r"(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)"
    r"(?:-((?:0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)"
    r"(?:\.(?:0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*))?"
    r"(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?"
)


def check_tag(tag):
    if not tag.startswith(TAG_PREFIX) or not SEMVER.fullmatch(tag[len(TAG_PREFIX):]):
        raise ValueError(f"expected {TAG_PREFIX}MAJOR.MINOR.PATCH[-prerelease][+build]")


def changelog_section(tag, root=ROOT):
    """The body of CHANGELOG.md's "## X.Y.Z" section for tag (heading optionally
    "## [X.Y.Z]", then " — date" or nothing), without surrounding blank lines."""
    check_tag(tag)
    version = tag[len(TAG_PREFIX):]
    heading = re.compile(r"## \[?" + re.escape(version) + r"\]?(\s.*)?")
    body = None
    for line in (root / "CHANGELOG.md").read_text().splitlines():
        if body is None:
            if heading.fullmatch(line):
                body = []
        elif line.startswith("## "):
            break
        else:
            body.append(line)
    if body is None:
        raise ValueError(f'CHANGELOG.md has no "## {version}" section')
    return "\n".join(body).strip("\n")


def output(*args, cwd=ROOT):
    return subprocess.check_output(args, cwd=cwd, text=True).strip()


def make_list(target, root=ROOT):
    return output("make", "-s", "--no-print-directory", target, cwd=root).split()


def sha256(path):
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def literal(text, field, separator):
    matches = re.findall(r'^\s*' + field + r'\s*' + separator + r'\s*"([^"\n]+)"', text, re.M)
    if len(matches) != 1:
        raise ValueError(f"expected exactly one literal {field}")
    return matches[0]


def binary_metadata(source):
    """The id/version/api_version the binary reports on the wire, read from its source.

    Every package keeps its code under src/, next to its manifest and build files
    (Cargo.toml, or go.mod with the main package in src/)."""
    if (source / "Cargo.toml").exists():
        # Rust: the version comes from Cargo.toml via env!("CARGO_PKG_VERSION").
        main = (source / "src/main.rs").read_text()
        return {
            "id": literal(main, r"const EXT_ID: &str", "="),
            "version": literal((source / "Cargo.toml").read_text(), "version", "="),
            "api_version": literal(main, r"const API_VERSION: &str", "="),
        }
    main = (source / "src/main.go").read_text()
    return {key: literal(main, const, "=") for key, const in
            (("id", "extID"), ("version", "extVersion"), ("api_version", "apiVersion"))}


def package_metadata(root, dirname):
    """extension.mh's id/version/api_version and the executable's name, once the
    manifest is known to agree with what the binary reports (its source)."""
    source = root / dirname
    manifest = (source / "extension.mh").read_text()
    metadata = {key: literal(manifest, key, ":") for key in ("id", "version", "api_version")}
    if not SEMVER.fullmatch(metadata["version"]):
        raise ValueError(f"{dirname}: invalid package version")
    binary = binary_metadata(source)
    for key in ("id", "version", "api_version"):
        if metadata[key] != binary[key]:
            raise ValueError(f"{dirname}: manifest {key} differs from binary source")
    executable = literal(manifest, "executable", ":")
    if not executable.startswith("bin/"):
        raise ValueError(f"{dirname}: unexpected executable stem")
    return metadata, executable[len("bin/"):]


def check_versions(root=ROOT):
    """Every package's manifest agrees with its source; no archive needed."""
    return {name: package_metadata(root, name)[0]["version"] for name in make_list("list", root)}


def metadata_files(source):
    """What every archive holds besides its binaries, by name: the package's own
    files, and the repository's license (this directory is src/mhl-packages)."""
    files = {name: source / name for name in ("extension.mh", "README.md", "THIRD_PARTY_NOTICES.md")}
    files["LICENSE.md"] = source.parents[2] / "LICENSE.md"
    return files


def inspect_archive(root, dirname, platforms):
    metadata, name = package_metadata(root, dirname)
    source = root / dirname

    binaries = {
        f"{name}/bin/{name}-{platform.replace('/', '-')}" +
        (".exe" if platform.startswith("windows/") else "")
        for platform in platforms
    }
    metadata_sources = metadata_files(source)
    expected = binaries | {f"{name}/{filename}" for filename in metadata_sources}
    archive = root / "dist/release" / f"{name}.tar.gz"
    if archive.stat().st_size > 256 * 1024 * 1024:
        raise ValueError(f"{name}: archive exceeds runtime download limit")
    with tarfile.open(archive, "r:gz") as tar:
        files = {}
        for member in tar:
            if member.isdir() and member.name in (name, f"{name}/bin"):
                continue
            if not member.isfile() or member.name not in expected or member.name in files:
                raise ValueError(f"{name}: unexpected archive entry {member.name}")
            if member.size <= 0 or member.size > 256 * 1024 * 1024:
                raise ValueError(f"{name}: invalid size for {member.name}")
            if member.name in binaries and not member.mode & 0o111:
                raise ValueError(f"{name}: binary is not executable: {member.name}")
            files[member.name] = member
        if files.keys() != expected:
            raise ValueError(f"{name}: incomplete archive; missing {sorted(expected - files.keys())}")
        for filename, path in metadata_sources.items():
            if tar.extractfile(files[f"{name}/{filename}"]).read() != path.read_bytes():
                raise ValueError(f"{name}: packaged {filename} differs from source")
    return {"name": name, "dir": dirname, **metadata, "archive": archive.name, "sha256": sha256(archive)}


def packages(root=ROOT):
    platforms = make_list("platforms", root)
    return platforms, [inspect_archive(root, name, platforms) for name in make_list("list", root)]


def prepare(tag, runtime, root=ROOT):
    if tag != "snapshot":
        check_tag(tag)
    platforms, extensions = packages(root)
    # rustc run inside a Rust package so rustup honours its rust-toolchain.toml.
    rust_dirs = [ext["dir"] for ext in extensions if (root / ext["dir"] / "Cargo.toml").exists()]
    commit = output("git", "rev-parse", "HEAD", cwd=root)
    data = {
        "schema_version": 1,
        "tag": tag,
        "source_commit": commit,
        "runtime": {"version": output(str(runtime), "version")},
        "go_version": output("go", "version"),
        "rust_version": output("rustc", "--version", cwd=root / rust_dirs[0]) if rust_dirs else None,
        "platforms": platforms,
        "extensions": extensions,
    }
    dest = root / "dist/release"
    (dest / "release.json").write_text(json.dumps(data, indent=2) + "\n")
    assets = sorted([ext["archive"] for ext in extensions] + ["release.json"])
    (dest / "SHA256SUMS").write_text("".join(f"{sha256(dest / name)}  {name}\n" for name in assets))
    verify(tag, root)


def verify(tag=None, root=ROOT):
    platforms, extensions = packages(root)
    dest = root / "dist/release"
    assets = {ext["archive"] for ext in extensions} | {"release.json"}
    if {p.name for p in dest.iterdir()} != assets | {"SHA256SUMS"}:
        raise ValueError("release directory must contain exactly the official assets")
    checksums = {}
    for line in (dest / "SHA256SUMS").read_text().splitlines():
        match = re.fullmatch(r"([0-9a-f]{64})  ([A-Za-z0-9_.-]+)", line)
        if not match or match[2] in checksums:
            raise ValueError("malformed or duplicate checksum entry")
        checksums[match[2]] = match[1]
    if checksums.keys() != assets:
        raise ValueError("checksums must cover every official asset exactly once")
    for name, digest in checksums.items():
        if sha256(dest / name) != digest:
            raise ValueError(f"checksum mismatch: {name}")
    data = json.loads((dest / "release.json").read_text())
    if data["tag"] != "snapshot":
        check_tag(data["tag"])
    if tag is not None and data["tag"] != tag:
        raise ValueError("bundle tag mismatch")
    commit = output("git", "rev-parse", "HEAD", cwd=root)
    if data["source_commit"] != commit:
        raise ValueError("bundle was built from a different commit")
    if data["schema_version"] != 1 or data["platforms"] != platforms or data["extensions"] != extensions:
        raise ValueError("bundle metadata does not match packages")
    return data


def needs_service(dirname, root=ROOT):
    return (root / dirname / "docker-compose.yml").exists()


# A smoke.sh exits 77 (the automake "skipped" status) when the runtime cannot
# load its package at all, e.g. mhl.a2a on a runtime that predates the extension
# precedence letting a package replace a built-in.
SMOKE_SKIPPED = 77


def smoke_ran(name, returncode, tag):
    """Whether a package's smoke ran (True) or was skipped (False), from its exit
    status. A skip is accepted only in a snapshot: a packages-v* release records
    the runtime it was tested with, so it must have exercised every package."""
    if returncode == 0:
        return True
    if returncode == SMOKE_SKIPPED:
        if tag != "snapshot":
            raise ValueError(f"{name}: the runtime cannot load it (smoke skipped); "
                             f"{tag} must be tested with a runtime that exercises every package")
        return False
    raise ValueError(f"{name}: smoke failed (exit {returncode})")


def smoke(runtime, selected=None, hermetic=False):
    data = verify()
    names = {ext["name"] for ext in data["extensions"]}
    if selected and selected not in names:
        raise ValueError(f"unknown extension: {selected}")
    handler = functools.partial(http.server.SimpleHTTPRequestHandler, directory=str(ROOT / "dist/release"))
    with http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler) as server:
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            for ext in data["extensions"]:
                if selected and selected != ext["name"]:
                    continue
                if hermetic and needs_service(ext["dir"]):
                    print(f"skip {ext['name']}: needs a docker-compose service")
                    continue
                url = f"http://127.0.0.1:{server.server_port}/{ext['archive']}#sha256={ext['sha256']}"
                env = dict(os.environ, MHL=str(runtime), EXTENSION_SOURCE=url)
                result = subprocess.run(["bash", str(ROOT / ext["dir"] / "smoke.sh")], env=env, timeout=180)
                if not smoke_ran(ext["name"], result.returncode, data["tag"]):
                    print(f"skip {ext['name']}: the runtime cannot load it (accepted for a snapshot only)")
        finally:
            server.shutdown()
            thread.join()


def notes(root=ROOT):
    """The GitHub Release body: the verified bundle's packages, then its CHANGELOG.md section."""
    data = verify(root=root)
    lines = [
        f"Official extension bundle `{data['tag']}`.\n",
        f"Tested with runtime `{data['runtime']['version']}` at commit `{data['source_commit']}`.\n",
        "Platforms: " + ", ".join(data["platforms"]) + ".\n",
        "| Package | Version | API |\n| --- | --- | --- |",
        *(f"| {ext['name']} | {ext['version']} | {ext['api_version']} |" for ext in data["extensions"]),
        "\nInstall a .tar.gz release asset with `mhl extension install <asset-url>#sha256=<SHA256SUMS entry>`.",
        "The runtime selects the host binary. See release.json for package versions and hashes.",
    ]
    changes = changelog_section(data["tag"], root) if data["tag"] != "snapshot" else ""
    if changes:
        lines.append("\n## What's new\n\n" + changes)
    return "\n".join(lines) + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("check-tag").add_argument("tag")
    sub.add_parser("changelog", help="Print the tag's CHANGELOG.md section").add_argument("tag")
    sub.add_parser("check-versions", help="Each package's manifest agrees with its source")
    prep = sub.add_parser("prepare")
    prep.add_argument("--tag", default="snapshot")
    prep.add_argument("--runtime", type=Path, required=True)
    sub.add_parser("verify").add_argument("--tag")
    test = sub.add_parser("smoke")
    test.add_argument("--runtime", type=Path, required=True)
    test.add_argument("--extension", help="Run one package locally; CI tests all packages")
    test.add_argument("--hermetic", action="store_true", help="Skip packages that need a docker-compose service")
    sub.add_parser("notes")
    args = parser.parse_args()
    if args.command == "check-tag":
        check_tag(args.tag)
    elif args.command == "changelog":
        print(changelog_section(args.tag))
    elif args.command == "check-versions":
        for name, version in check_versions().items():
            print(f"{name} {version}")
    elif args.command == "prepare":
        prepare(args.tag, args.runtime.resolve())
    elif args.command == "verify":
        verify(args.tag)
    elif args.command == "smoke":
        smoke(args.runtime.resolve(), args.extension, args.hermetic)
    else:
        print(notes(), end="")


if __name__ == "__main__":
    main()
