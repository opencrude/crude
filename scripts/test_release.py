#!/usr/bin/env python3
"""Release names, redistribution material and exact two-platform manifests."""

import argparse
import base64
import io
import hashlib
import json
import os
import shutil
import subprocess
from pathlib import Path
import re
import tarfile
import tempfile
import unittest
from unittest import mock
import zipfile

import release


class ReleaseTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(dir=os.environ.get("CRUDE_TEMP_DIR"))
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.stage = self.root / "stage"
        self.stage.mkdir()
        self.output = self.root / "dist"
        self.output.mkdir()
        for name in ("crude", "crude.exe", "LICENSE-MIT", "LICENSE-APACHE", "README.md",
                     "crude-icon.png", "crude-icon.svg", "crude-icon.ico"):
            (self.stage / name).write_text(name, encoding="utf-8")
        (self.stage / "licenses/dependency").mkdir(parents=True)
        (self.stage / "licenses/dependency/LICENSE").write_text("fixture", encoding="utf-8")
        (self.stage / "fonts").mkdir()
        for name in ("CrudeRTL-Regular.ttf", "CrudeRTL-Bold.ttf", "LICENSE-DejaVu", "LICENSE-Vazir-Code", "LICENSE-Lobe-Icons"):
            (self.stage / "fonts" / name).write_text(name, encoding="utf-8")
        release.copy_embedded_notices(self.stage)
        self.args = argparse.Namespace(directory=self.output, version="v0.1.0")

    def test_safe_versions(self):
        for version in ("v0.1.0", "v10.20.30", "v0.1.0-beta.1"):
            self.assertEqual(release.validate_version(version), version)
        for version in ("1.0.0", "v1.0", "../v1.0.0", "v1.0.0/x", "v1.0.0\n", "v01.0.0", "v1.0.0-beta.01", "$(bad)"):
            with self.subTest(version=version), self.assertRaises(ValueError):
                release.validate_version(version)

    def test_embedded_renderer_notices(self):
        for module in (release.ROOT / "tui/imagepreview").glob("*codec.wasm.gz"):
            codec = module.name.removesuffix("codec.wasm.gz")
            source = release.ROOT / "tools" / (codec + "codec") / "NOTICE"
            packaged = self.stage / "licenses" / (codec.upper() + "-CODEC-NOTICES")
            self.assertEqual(source.read_bytes(), packaged.read_bytes())

    def test_exact_archive_contract(self):
        linux = release.package(self.stage, self.output, "v0.1.0", "linux")
        windows = release.package(self.stage, self.output, "v0.1.0", "windows")
        self.assertEqual(linux.name, "crude_v0.1.0_linux_amd64.tar.gz")
        self.assertEqual(windows.name, "crude_v0.1.0_windows_amd64.zip")
        with tarfile.open(linux) as archive:
            names = archive.getnames()
            self.assertIn("crude", names)
            self.assertNotIn("crude.exe", names)
            self.assertIn("licenses/dependency/LICENSE", names)
            self.assertIn("licenses/SYNTAX-QUERIES-NOTICE", names)
            # The installers read these for the window icon and menu entry.
            for icon in ("crude-icon.png", "crude-icon.svg", "crude-icon.ico"):
                self.assertIn(icon, names)
            # The window installers register the right-to-left font.
            for font in ("fonts/CrudeRTL-Regular.ttf", "fonts/CrudeRTL-Bold.ttf",
                         "fonts/LICENSE-DejaVu", "fonts/LICENSE-Vazir-Code", "fonts/LICENSE-Lobe-Icons"):
                self.assertIn(font, names)
            for name, source in release.EMBEDDED_NOTICES.items():
                notice = archive.extractfile(f"licenses/{name}")
                assert notice is not None
                self.assertEqual(notice.read(), (release.ROOT / source).read_bytes())
        with zipfile.ZipFile(windows) as archive:
            names = archive.namelist()
            self.assertIn("crude.exe", names)
            self.assertNotIn("crude", names)
            self.assertIn("licenses/dependency/LICENSE", names)
            self.assertIn("fonts/CrudeRTL-Regular.ttf", names)
            self.assertEqual(archive.read("fonts/LICENSE-Vazir-Code"), b"LICENSE-Vazir-Code")
            for name, source in release.EMBEDDED_NOTICES.items():
                self.assertEqual(archive.read(f"licenses/{name}"), (release.ROOT / source).read_bytes())
        release.combine(self.args)
        lines = (self.output / "SHA256SUMS").read_text().splitlines()
        self.assertEqual(len(lines), 3)
        self.assertEqual([line[66:] for line in lines], [linux.name, windows.name, release.WINDOWS_SETUP])
        with self.assertRaises(ValueError):
            release.package(self.stage, self.output, "v0.1.0", "linux")

    def test_reject_missing_extra_and_corrupt_artifacts(self):
        release.package(self.stage, self.output, "v0.1.0", "linux")
        with self.assertRaises(ValueError):
            release.combine(self.args)
        windows = release.package(self.stage, self.output, "v0.1.0", "windows")
        extra = self.output / "surprise.exe"
        extra.write_text("unexpected")
        with self.assertRaises(ValueError):
            release.combine(self.args)
        extra.unlink()
        windows.write_text("corrupted in transit")
        with self.assertRaises(ValueError):
            release.combine(self.args)

    def test_standalone_setup_must_be_the_archived_program(self):
        for target in ("linux", "windows"):
            release.package(self.stage, self.output, self.args.version, target)
        setup = self.output / release.WINDOWS_SETUP
        setup.write_bytes(b"other image")
        (self.output / (setup.name + ".sha256")).write_text(f"{release.sha256(setup)}  {setup.name}\n", encoding="ascii")
        with self.assertRaisesRegex(ValueError, "differs"):
            release.combine(self.args)

    def test_native_payload_carries_release_material_not_scripts(self):
        pins = {"ProfileFace": "JetBrainsMono NF, Crude RTL", "ProfileSize": 12}
        overlay = release.windows_overlay(self.stage, pins)
        source, replacement = next(iter(json.loads(overlay.read_text())["Replace"].items()))
        self.assertEqual(Path(source).name, "payload_windows.go")
        encoded = Path(replacement).read_text().split('"')[1]
        with zipfile.ZipFile(io.BytesIO(base64.b64decode(encoded))) as archive:
            self.assertEqual(json.loads(archive.read("setup.json")), pins)
            self.assertEqual(archive.read("fonts/CrudeRTL-Regular.ttf"), b"CrudeRTL-Regular.ttf")
            self.assertIn("licenses/dependency/LICENSE", archive.namelist())
            self.assertNotIn("crude.exe", archive.namelist())
            self.assertNotIn("install.ps1", archive.namelist())

    def test_missing_notices_fail_closed(self):
        (self.stage / "LICENSE-APACHE").unlink()
        with self.assertRaises(ValueError):
            release.package(self.stage, self.output, "v0.1.0", "linux")

    def test_reviewed_go_notices_are_verified_and_copied(self):
        source = self.root / "module"
        notices = {"part/LICENSE_ONE": b"first reviewed notice\n", "LICENSE": b"second reviewed notice\n"}
        for name, data in notices.items():
            path = source / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(data)
        reviewed = {"example.test/one": {
            "version": "v1.0.0", "ignore": "example.test/one/part",
            "files": {name: hashlib.sha256(data).hexdigest() for name, data in notices.items()},
        }}
        module = {"Version": "v1.0.0", "Dir": str(source)}
        with (
            mock.patch.object(release, "REVIEWED_NOTICES", reviewed),
            mock.patch.object(release, "run", return_value=json.dumps(module)) as metadata,
            mock.patch.object(release.subprocess, "run") as collect,
        ):
            release.save_go_notices(self.stage)
            metadata.assert_called_once_with("go", "list", "-m", "-json", "example.test/one")
            collect.assert_called_once_with(
                ["go-licenses", "save", ".", "--ignore=crude", "--ignore=example.test/one/part",
                 f"--save_path={self.stage / 'licenses/go'}"], cwd=release.ROOT, check=True
            )
            for name, data in notices.items():
                self.assertEqual((self.stage / "licenses/go/example.test/one" / name).read_bytes(), data)

            collect.reset_mock()
            for change in ({"Version": "v0.0.0-other"}, {"Replace": {"Dir": "different-source"}}, {"Dir": ""}):
                with self.subTest(change=change):
                    metadata.return_value = json.dumps(module | change)
                    with self.assertRaisesRegex(ValueError, "review the notices of example.test/one"):
                        release.save_go_notices(self.stage)
            metadata.return_value = json.dumps(module)
            path = source / "LICENSE"
            path.write_bytes(b"changed")
            with self.assertRaisesRegex(ValueError, "notice changed: example.test/one/LICENSE"):
                release.save_go_notices(self.stage)
            path.unlink()
            with self.assertRaisesRegex(ValueError, "notice is missing: example.test/one/LICENSE"):
                release.save_go_notices(self.stage)
            collect.assert_not_called()

    def test_missing_icon_fails_closed(self):
        (self.stage / "crude-icon.ico").unlink()
        for target in release.TARGETS:
            with self.subTest(target=target), self.assertRaises(ValueError):
                release.package(self.stage, self.output, "v0.1.0", target)

    def test_missing_font_fails_closed(self):
        shutil.rmtree(self.stage / "fonts")
        for target in release.TARGETS:
            with self.subTest(target=target), self.assertRaises(ValueError):
                release.package(self.stage, self.output, "v0.1.0", target)

    def test_checked_in_font_is_complete(self):
        # The release copies these files; scripts/build_rtl_font.py writes them.
        for name in ("CrudeRTL-Regular.ttf", "CrudeRTL-Bold.ttf", "LICENSE-DejaVu", "LICENSE-Vazir-Code", "LICENSE-Lobe-Icons"):
            self.assertTrue((release.ROOT / "assets/fonts" / name).is_file(), name)

    def test_missing_rtl_font_license_fails_closed(self):
        (self.stage / "fonts" / "LICENSE-Vazir-Code").unlink()
        for target in release.TARGETS:
            with self.subTest(target=target), self.assertRaisesRegex(ValueError, "LICENSE-Vazir-Code"):
                release.package(self.stage, self.output, "v0.1.0", target)

    def test_missing_embedded_notices_fail_closed(self):
        expected = ("TYPST-PACKAGE-NOTICES", "CETZ-SOURCES.tar.gz",
                    "SYNTAX-QUERIES-NOTICE", "PDF-ENGINE-NOTICES", "CODEX-NOTICE", "EMMET-LICENSES",
                    "EDITOR-TEMPLATE-LICENSES", "EDITOR-PAIR-LICENSE", "EDITOR-TAG-LICENSE")
        for name in expected:
            (self.stage / "licenses" / name).unlink()
            for target in release.TARGETS:
                with self.subTest(name=name, target=target), self.assertRaisesRegex(ValueError, name):
                    release.package(self.stage, self.output, "v0.1.0", target)
            release.copy_embedded_notices(self.stage)

    def test_editor_asset_check_stops_release_build(self):
        args = argparse.Namespace(version="v0.1.0", output=self.output)
        refused = subprocess.CalledProcessError(1, ["go", "test"])
        with (
            mock.patch.object(release.sys, "platform", "win32"),
            mock.patch.object(release.platform, "machine", return_value="AMD64"),
            mock.patch.object(release, "run", side_effect=["", ""]) as run,
            mock.patch.object(release.subprocess, "run", side_effect=refused) as test_assets,
            mock.patch.object(release, "package") as package,
        ):
            with self.assertRaises(subprocess.CalledProcessError) as result:
                release.build(args)
            self.assertIs(result.exception, refused)
            run.assert_called_with("go", "run", "./tools/wiregen", "-check")
            test_assets.assert_called_once_with(["go", "test", "./text/emmet", "./text/snippet"], cwd=release.ROOT, check=True)
            package.assert_not_called()
        self.assertEqual(list(self.output.iterdir()), [])

    def test_native_dependency_layout(self):
        prefix = release.ROOT / "third_party/libghostty-vt"
        self.assertFalse((release.ROOT / "deps").exists())
        for name in ("GHOSTTY_PIN", "GHOSTTY_PIN.ps1", "GHOSTTY-LICENSE", "NATIVE-NOTICES", "CRUDE.md"):
            with self.subTest(name=name):
                self.assertTrue((prefix / name).is_file())
        match = re.search(r"^GHOSTTY_COMMIT=([0-9a-f]{40})$", (prefix / "GHOSTTY_PIN").read_text(), re.MULTILINE)
        assert match is not None, "GHOSTTY_PIN has no GHOSTTY_COMMIT line"
        pin = match.group(1)
        self.assertIn(pin, (prefix / "GHOSTTY_PIN.ps1").read_text())
        self.assertIn(pin, (prefix / "NATIVE-NOTICES").read_text())
        patch = (prefix / "GHOSTTY_PIN.resize.patch").read_bytes()
        blob = hashlib.sha1(f"blob {len(patch)}\0".encode() + patch, usedforsecurity=False).hexdigest()
        self.assertIn(f"GHOSTTY_PATCH_BLOB={blob}\n", (prefix / "GHOSTTY_PIN").read_text())
        self.assertIn(f'$GHOSTTY_PATCH_BLOB = "{blob}"', (prefix / "GHOSTTY_PIN.ps1").read_text())

    def test_native_cache_does_not_overwrite_checked_in_metadata(self):
        action = (release.ROOT / ".github/actions/setup-native/action.yml").read_text()
        paths = re.findall(r"^          (third_party/libghostty-vt\S*)$", action, re.MULTILINE)
        generated = {"include", "lib", "share", ".crude-pin", ".crude-cpu"}
        self.assertEqual(len(paths), 2 * len(generated))  # Restore and save.
        self.assertEqual(set(paths), {f"third_party/libghostty-vt/{name}" for name in generated})
        self.assertIn("hashFiles('third_party/libghostty-vt/GHOSTTY_PIN*'", action)

    def test_only_conventions_runs_automatically(self):
        expected = {
            "conventions.yml": {"push", "pull_request"},
            "tui.yml": {"workflow_dispatch"},
            "release.yml": {"workflow_dispatch"},
            "native-preflight.yml": {"workflow_dispatch"},
            "mcp-conformance.yml": {"workflow_dispatch"},
            "public-install-smoke.yml": {"workflow_dispatch"},
            "verify.yml": {"workflow_call"},
        }
        workflows = release.ROOT / ".github/workflows"
        self.assertEqual({path.name for path in workflows.glob("*.yml")}, set(expected))
        for name, triggers in expected.items():
            with self.subTest(workflow=name):
                text = (workflows / name).read_text()
                events = text.split("\non:\n", 1)[1].split("\npermissions:", 1)[0]
                self.assertEqual(set(re.findall(r"^  ([a-z_]+):", events, re.MULTILINE)), triggers)

    def test_release_has_explicit_verified_and_instant_modes(self):
        workflow = (release.ROOT / ".github/workflows/release.yml").read_text(encoding="utf-8")
        self.assertIn("mode:", workflow)
        self.assertIn("default: verified", workflow)
        self.assertIn("          - verified\n", workflow)
        self.assertIn("          - instant\n", workflow)
        self.assertIn("if: ${{ inputs.mode == 'verified' }}", workflow)
        self.assertIn("inputs.mode == 'instant'", workflow)
        self.assertIn("needs.verify.result == 'skipped'", workflow)
        # The title stays the plain version; only the body records the mode.
        self.assertIn('title="Crude $RELEASE_TAG"', workflow)
        self.assertNotIn("(instant)", workflow)
        self.assertIn("Instant release.", workflow)
        self.assertIn("deliberately skipped the full verification chain", workflow)

    def test_every_external_action_is_pinned_to_a_full_commit(self):
        workflows = release.ROOT / ".github/workflows"
        for path in sorted(workflows.glob("*.yml")):
            for reference in re.findall(r"^\s*-?\s*uses:\s*(\S+)", path.read_text(encoding="utf-8"), re.MULTILINE):
                if reference.startswith("./"):
                    continue
                name, _, revision = reference.partition("@")
                with self.subTest(workflow=path.name, action=name):
                    self.assertRegex(revision, r"^[0-9a-f]{40}$", "actions must be pinned by commit")


if __name__ == "__main__":
    unittest.main()
