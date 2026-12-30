import io
import json
from pathlib import Path
import tarfile
import tempfile
import unittest
from unittest.mock import patch

import package_release as release


class ReleaseTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        # The layout of the repository: LICENSE.md two levels above the packages.
        self.root = Path(self.tmp.name) / "src/mhl-packages"
        self.root.mkdir(parents=True)
        (Path(self.tmp.name) / "LICENSE.md").write_text("Example license\n")
        self.name = "mhl-store-example"
        self.platforms = ["linux/amd64", "windows/arm64"]
        source = self.root / self.name
        source.mkdir()
        (source / "extension.mh").write_text(
            'extensible store {\n    manifest: {\n'
            '        id: "dev.mhl.example",\n        version: "1.2.3",\n'
            '        api_version: "1",\n        executable: "bin/mhl-store-example"\n    }\n}\n'
        )
        # Code lives under src/, apart from the manifest and build files.
        (source / "src").mkdir()
        (source / "src/main.go").write_text(
            'const (\n extID = "dev.mhl.example"\n extVersion = "1.2.3"\n apiVersion = "1"\n)\n'
        )
        (source / "README.md").write_text("Example package\n")
        (source / "THIRD_PARTY_NOTICES.md").write_text("Example notices\n")
        self.dest = self.root / "dist/release"
        self.dest.mkdir(parents=True)
        self.write_archive()
        self.lists = patch.object(release, "make_list", side_effect=lambda target, root: (
            self.platforms if target == "platforms" else [self.name]
        ))
        self.lists.start()
        self.addCleanup(self.lists.stop)
        self.commands = patch.object(release, "output", return_value="abc123")
        self.commands.start()
        self.addCleanup(self.commands.stop)
        release.prepare("packages-v1.0.0", Path("/fake/mhl"), self.root)

    def write_archive(self, missing=None, extra=None, mode=0o755):
        files = {
            f"{self.name}/{filename}": (path.read_bytes(), 0o644)
            for filename, path in release.metadata_files(self.root / self.name).items()
        }
        for platform in self.platforms:
            filename = f"{self.name}/bin/{self.name}-{platform.replace('/', '-')}"
            if platform.startswith("windows/"):
                filename += ".exe"
            files[filename] = (b"test binary", mode)
        if missing:
            del files[missing]
        if extra:
            files[extra] = (b"unexpected", 0o644)
        with tarfile.open(self.dest / f"{self.name}.tar.gz", "w:gz") as archive:
            for filename, (content, permissions) in files.items():
                member = tarfile.TarInfo(filename)
                member.size = len(content)
                member.mode = permissions
                archive.addfile(member, io.BytesIO(content))

    def verify(self):
        return release.verify("packages-v1.0.0", self.root)

    def test_complete_bundle(self):
        self.assertEqual(self.verify()["extensions"][0]["version"], "1.2.3")

    def test_missing_checksum_is_rejected_even_when_archive_exists(self):
        path = self.dest / "SHA256SUMS"
        path.write_text(next(line for line in path.read_text().splitlines(True) if "release.json" in line))
        with self.assertRaisesRegex(ValueError, "every official asset"):
            self.verify()

    def test_duplicate_checksum_is_rejected(self):
        path = self.dest / "SHA256SUMS"
        path.write_text(path.read_text() * 2)
        with self.assertRaisesRegex(ValueError, "duplicate"):
            self.verify()

    def test_changed_asset_is_rejected(self):
        with (self.dest / f"{self.name}.tar.gz").open("ab") as stream:
            stream.write(b"changed")
        with self.assertRaisesRegex(ValueError, "checksum mismatch"):
            self.verify()

    def test_missing_platform_is_rejected(self):
        self.write_archive(missing=f"{self.name}/bin/{self.name}-windows-arm64.exe")
        with self.assertRaisesRegex(ValueError, "incomplete archive"):
            self.verify()

    def test_missing_license_is_rejected(self):
        for filename in ("LICENSE.md", "THIRD_PARTY_NOTICES.md"):
            with self.subTest(filename=filename):
                self.write_archive(missing=f"{self.name}/{filename}")
                with self.assertRaisesRegex(ValueError, "incomplete archive"):
                    self.verify()

    def test_stale_notices_are_rejected(self):
        (self.root / self.name / "THIRD_PARTY_NOTICES.md").write_text("Changed\n")
        with self.assertRaisesRegex(ValueError, "differs from source"):
            self.verify()

    def test_extra_archive_entry_is_rejected(self):
        self.write_archive(extra="../outside")
        with self.assertRaisesRegex(ValueError, "unexpected archive entry"):
            self.verify()

    def test_binary_requires_executable_permission(self):
        self.write_archive(mode=0o644)
        with self.assertRaisesRegex(ValueError, "not executable"):
            self.verify()

    def test_manifest_and_wire_version_must_match(self):
        path = self.root / self.name / "src/main.go"
        path.write_text(path.read_text().replace('"1.2.3"', '"1.2.4"'))
        with self.assertRaisesRegex(ValueError, "differs from binary source"):
            self.verify()

    def test_notes_list_packages_then_changelog_section(self):
        (self.root / "CHANGELOG.md").write_text(
            "# Changelog\n\n## Unreleased\n\n## 1.0.0 — 2026-12-05\n\n### Fixed\n\n- A fix.\n\n## 0.9.0\n\n- Old.\n"
        )
        text = release.notes(self.root)
        self.assertIn("Official extension bundle `packages-v1.0.0`.", text)
        self.assertIn(f"| {self.name} | 1.2.3 | 1 |", text)
        self.assertTrue(text.endswith("## What's new\n\n### Fixed\n\n- A fix.\n"), text)

    def test_notes_require_the_changelog_section(self):
        (self.root / "CHANGELOG.md").write_text("# Changelog\n\n## Unreleased\n\n- Not released yet.\n")
        with self.assertRaisesRegex(ValueError, 'no "## 1.0.0" section'):
            release.notes(self.root)

    def test_go_source_outside_src_is_not_read(self):
        # The old flat layout (main.go next to extension.mh) no longer counts.
        source = self.root / self.name
        (source / "src/main.go").rename(source / "main.go")
        with self.assertRaises(FileNotFoundError):
            release.check_versions(self.root)

    def test_check_versions_needs_no_archive(self):
        (self.dest / f"{self.name}.tar.gz").unlink()
        self.assertEqual(release.check_versions(self.root), {self.name: "1.2.3"})
        path = self.root / self.name / "src/main.go"
        path.write_text(path.read_text().replace('"1.2.3"', '"1.2.4"'))
        with self.assertRaisesRegex(ValueError, "differs from binary source"):
            release.check_versions(self.root)

    def make_rust(self):
        source = self.root / self.name
        (source / "src/main.go").unlink()
        (source / "src/main.rs").write_text(
            'const EXT_ID: &str = "dev.mhl.example";\n'
            'const EXT_VERSION: &str = env!("CARGO_PKG_VERSION");\n'
            'const API_VERSION: &str = "1";\n'
        )
        (source / "Cargo.toml").write_text(
            '[package]\nname = "mhl-store-example"\nversion = "1.2.3"\n\n'
            '[dependencies]\nrusqlite = { version = "0.40" }\n'
        )
        return source

    def test_rust_package_reads_cargo_version(self):
        self.make_rust()
        self.verify()

    def test_rust_manifest_and_cargo_version_must_match(self):
        source = self.make_rust()
        path = source / "Cargo.toml"
        path.write_text(path.read_text().replace('"1.2.3"', '"1.2.4"'))
        with self.assertRaisesRegex(ValueError, "differs from binary source"):
            self.verify()

    def test_rust_manifest_and_wire_id_must_match(self):
        source = self.make_rust()
        path = source / "src/main.rs"
        path.write_text(path.read_text().replace("dev.mhl.example", "dev.mhl.other"))
        with self.assertRaisesRegex(ValueError, "differs from binary source"):
            self.verify()

    def test_tag_and_commit_must_match(self):
        with self.assertRaisesRegex(ValueError, "bundle tag mismatch"):
            release.verify("packages-v2.0.0", self.root)
        self.commands.stop()
        with patch.object(release, "output", return_value="different-commit"):
            with self.assertRaisesRegex(ValueError, "different commit"):
                self.verify()

    def test_metadata_cannot_override_package_versions(self):
        path = self.dest / "release.json"
        data = json.loads(path.read_text())
        data["extensions"][0]["version"] = "9.0.0"
        path.write_text(json.dumps(data))
        checksums = self.dest / "SHA256SUMS"
        lines = checksums.read_text().splitlines()
        checksums.write_text("\n".join(
            f"{release.sha256(path)}  release.json" if line.endswith("  release.json") else line
            for line in lines
        ) + "\n")
        with self.assertRaisesRegex(ValueError, "metadata does not match"):
            self.verify()


class TagTests(unittest.TestCase):
    def test_tag_namespace_and_semver(self):
        for tag in ("packages-v0.1.0", "packages-v1.2.3-rc.1", "packages-v1.2.3+build.4"):
            with self.subTest(tag=tag):
                release.check_tag(tag)
        # v* is the language's, extensions-v* the VS Code extension's, studio-v* the studio's.
        for tag in ("1.2.3", "main", "v1.2.3", "extensions-v1.2.3", "studio-v1.2.3",
                    "packages-1.2.3", "packages-v01.2.3", "packages-v1.2.3-01",
                    "packages-v1.2.3;echo bad", "packages-v1.2", "packages-v1.2.3\n"):
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                release.check_tag(tag)

    def test_changelog_section(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "CHANGELOG.md").write_text(
                "# Changelog\n\n## Unreleased\n\n"
                "## 1.1.0-beta.1 — 2026-12-06\n\n- Beta.\n\n"
                "## 1.0.0 — 2026-12-05\n\n### Added\n\n- One.\n- Two.\n\n"
                "## [0.9.0]\n\n- Old.\n"
            )
            self.assertEqual(release.changelog_section("packages-v1.0.0", root), "### Added\n\n- One.\n- Two.")
            self.assertEqual(release.changelog_section("packages-v1.1.0-beta.1", root), "- Beta.")
            self.assertEqual(release.changelog_section("packages-v0.9.0", root), "- Old.")
            for tag in ("packages-v1.1.0", "packages-v2.0.0"):
                with self.subTest(tag=tag), self.assertRaisesRegex(ValueError, "no \"## "):
                    release.changelog_section(tag, root)

    def test_hermetic_smoke_skips_service_packages(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "mhl-store-service").mkdir()
            (root / "mhl-store-service/docker-compose.yml").write_text("services: {}\n")
            (root / "mhl-store-local").mkdir()
            self.assertTrue(release.needs_service("mhl-store-service", root))
            self.assertFalse(release.needs_service("mhl-store-local", root))


    def test_smoke_skip_is_accepted_only_in_a_snapshot(self):
        self.assertTrue(release.smoke_ran("mhl-a2a", 0, "packages-v1.0.0"))
        self.assertFalse(release.smoke_ran("mhl-a2a", release.SMOKE_SKIPPED, "snapshot"))
        with self.assertRaisesRegex(ValueError, "cannot load it"):
            release.smoke_ran("mhl-a2a", release.SMOKE_SKIPPED, "packages-v1.0.0")
        for tag in ("snapshot", "packages-v1.0.0"):
            with self.subTest(tag=tag), self.assertRaisesRegex(ValueError, "smoke failed"):
                release.smoke_ran("mhl-a2a", 1, tag)

if __name__ == "__main__":
    unittest.main()
