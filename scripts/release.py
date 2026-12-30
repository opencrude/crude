#!/usr/bin/env python3
"""Build/package native release binaries; combine exact matrix artifacts safely."""

import argparse
import base64
import io
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import zipfile


ROOT = Path(__file__).resolve().parent.parent
VERSION = re.compile(r"v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?")
TARGETS = {"linux": "tar.gz", "windows": "zip"}
RTL_FONT_FILES = ("CrudeRTL-Regular.ttf", "CrudeRTL-Bold.ttf",
                  "LICENSE-DejaVu", "LICENSE-Vazir-Code", "LICENSE-Lobe-Icons")
EMBEDDED_NOTICES = {
    "SVG-CODEC-NOTICES": "tools/svgcodec/NOTICE",
    "MERMAID-CODEC-NOTICES": "tools/mermaidcodec/NOTICE",
    "TYPST-CODEC-NOTICES": "tools/typstcodec/NOTICE",
    "TYPST-PACKAGE-NOTICES": "tools/typstcodec/PACKAGE-NOTICES",
    "CETZ-SOURCES.tar.gz": "tools/typstcodec/CETZ-SOURCES.tar.gz",
    "PDF-ENGINE-NOTICES": "tui/pdfdoc/NOTICE",
    "SYNTAX-QUERIES-NOTICE": "insight/syntax/queries/NOTICE",
    "CODEX-NOTICE": "agent/codexio/NOTICE",
    "EMMET-LICENSES": "text/emmet/licenses.txt",
    "EDITOR-TEMPLATE-LICENSES": "text/snippet/template_licenses.txt",
    "EDITOR-PAIR-LICENSE": "insight/catalog/LICENSE-VSCode",
    "EDITOR-TAG-LICENSE": "insight/syntax/LICENSE-TagRules",
}
# Notices that go-licenses cannot classify. A person read each one. The exact
# version and hashes stop packaging when a dependency or its notice changes.
REVIEWED_NOTICES = {
    # The Lucent notice of one subtree. The rest of Goja keeps its own check.
    "github.com/dop251/goja": {
        "version": "v0.0.0-20261209232028-59046cd90c27",
        "ignore": "github.com/dop251/goja/ftoa",
        "files": {
            "ftoa/LICENSE_LUCENE": "eb4df27f95a096a23d88e567331a4bee5590d22185942a1b0456197e29d03e59",
            "ftoa/internal/fast/LICENSE_V8": "a1ecb1a1e1d57c90ccb2455259db836c68942d83a885091bd4375a52e74bec9d",
        },
    },
    # One file with three permissive notices: BSD-3-Clause of goaec3 and of
    # WebRTC, and the notice of Ooura's FFT.
    "github.com/GetStream/goaec3": {
        "version": "v0.1.1",
        "ignore": "github.com/GetStream/goaec3",
        "files": {"LICENSE": "1e0106bb9745ce4618a71c93e90cabb421a07b21294547272e85839f3ba24e20"},
    },
}


def run(*args):
    return subprocess.check_output(args, cwd=ROOT, text=True).strip()


def validate_version(value):
    if not VERSION.fullmatch(value):
        raise ValueError("version must be vMAJOR.MINOR.PATCH (optionally -prerelease)")
    if "-" in value and any(part.isdigit() and len(part) > 1 and part.startswith("0") for part in value.split("-", 1)[1].split(".")):
        raise ValueError("numeric prerelease identifiers cannot have leading zeroes")
    return value


def asset_name(version, target):
    return f"crude_{validate_version(version)}_{target}_amd64.{TARGETS[target]}"


def sha256(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def copy_embedded_notices(stage):
    """Collect notices for original-module content that go-licenses skips."""
    destination = stage / "licenses"
    destination.mkdir(parents=True, exist_ok=True)
    for name, source in EMBEDDED_NOTICES.items():
        shutil.copyfile(ROOT / source, destination / name)


def save_go_notices(stage):
    """Keep automatic checks, with explicit notices for reviewed packages."""
    notices = {}
    for name, reviewed in REVIEWED_NOTICES.items():
        module = json.loads(run("go", "list", "-m", "-json", name))
        if module.get("Version") != reviewed["version"] or module.get("Replace") or not module.get("Dir"):
            raise ValueError(f"review the notices of {name} for the resolved dependency before packaging")
        for file, digest in reviewed["files"].items():
            path = Path(module["Dir"]) / file
            if not path.is_file():
                raise ValueError(f"notice is missing: {name}/{file}")
            data = path.read_bytes()
            if hashlib.sha256(data).hexdigest() != digest:
                raise ValueError(f"notice changed: {name}/{file}; review it before packaging")
            notices[f"{name}/{file}"] = data

    destination = stage / "licenses/go"
    ignored = [f"--ignore={reviewed['ignore']}" for reviewed in REVIEWED_NOTICES.values()]
    subprocess.run(["go-licenses", "save", ".", "--ignore=crude", *ignored,
                    f"--save_path={destination}"], cwd=ROOT, check=True)
    for name, data in notices.items():
        path = destination / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)


def check_notices(_args):
    with tempfile.TemporaryDirectory(prefix="crude-notices-") as temporary:
        save_go_notices(Path(temporary))


WINDOWS_SETUP = "crude-setup.exe"


def windows_overlay(stage, pins):
    """Compile the release material into the same PE that runs the IDE."""
    payload = io.BytesIO()
    with zipfile.ZipFile(payload, "w", compression=zipfile.ZIP_DEFLATED) as archive:
        for path in sorted(stage.rglob("*")):
            if path.is_file() and path.name != "crude.exe":
                archive.write(path, path.relative_to(stage).as_posix())
        archive.writestr("setup.json", json.dumps(pins))
    source = ROOT / "app/internal/releaseupdate/payload_windows.go"
    embedded = stage / "payload_windows.go"
    encoded = base64.b64encode(payload.getvalue()).decode("ascii")
    embedded.write_text(f'package releaseupdate\nconst setupPayload = "{encoded}"\n', encoding="ascii")
    overlay = stage / "overlay.json"
    overlay.write_text(json.dumps({"Replace": {str(source): str(embedded)}}), encoding="ascii")
    return overlay


def windows_pins():
    # The PowerShell distribution and the native setup share one source of
    # pinned asset URLs and checksums. No installer is run during packaging.
    return json.loads(run("pwsh", "-NoProfile", "-NonInteractive", "-Command", """
        $ErrorActionPreference = 'Stop'
        . ./install.ps1
        $window = Get-CrudeWindowPaths
        $git = Get-CrudeGitPaths
        @{ FontSource=$window.FontSource; FontSHA256=$window.FontSHA256; GUID=$window.Guid; ProfileFace=$window.ProfileFace; ProfileSize=$window.ProfileSize;
           GitAsset=$git.Asset; GitReleaseURL=$git.ReleaseUrl; GitSHA256=$git.Sha256 } | ConvertTo-Json -Compress
    """))


def package(stage, output, version, target):
    """Package only the staged executable and its redistribution material."""
    name = asset_name(version, target)
    destination = output / name
    if destination.exists():
        raise ValueError(f"refusing to overwrite existing artifact: {destination}")
    executable = "crude.exe" if target == "windows" else "crude"
    entries = [stage / executable, stage / "LICENSE-MIT", stage / "LICENSE-APACHE", stage / "README.md",
               stage / "crude-icon.png", stage / "crude-icon.svg", stage / "crude-icon.ico", stage / "licenses",
               stage / "fonts"]
    if not all(path.exists() for path in entries):
        raise ValueError("release is missing its binary, icon, font or redistribution notices")
    for font_file in RTL_FONT_FILES:
        if not (stage / "fonts" / font_file).is_file():
            raise ValueError(f"release is missing fonts/{font_file}")
    for notice in EMBEDDED_NOTICES:
        if not (stage / "licenses" / notice).is_file():
            raise ValueError(f"release is missing licenses/{notice}")
    if target == "linux":
        with tarfile.open(destination, "w:gz") as archive:
            for path in entries:
                archive.add(path, arcname=path.name)
    else:
        with zipfile.ZipFile(destination, "w", compression=zipfile.ZIP_DEFLATED) as archive:
            for path in entries:
                if path.is_file():
                    archive.write(path, path.name)
                else:
                    for member in sorted(path.rglob("*")):
                        archive.write(member, member.relative_to(stage).as_posix())
    (output / f"{name}.sha256").write_text(f"{sha256(destination)}  {name}\n", encoding="ascii")
    if target == "windows":
        setup = output / WINDOWS_SETUP
        if setup.exists():
            raise ValueError(f"refusing to overwrite existing artifact: {setup}")
        shutil.copyfile(stage / executable, setup)
        (output / (WINDOWS_SETUP + ".sha256")).write_text(f"{sha256(setup)}  {WINDOWS_SETUP}\n", encoding="ascii")
    return destination


def build(args):
    version = validate_version(args.version)
    target = {"linux": "linux", "win32": "windows"}.get(sys.platform)
    if target is None or platform.machine().lower() not in ("amd64", "x86_64"):
        raise ValueError("release builds require a native Linux/Windows x86-64 runner")
    dirty = run("git", "status", "--porcelain")
    if dirty:
        raise ValueError(
            "release builds require a clean committed checkout (including generated terminfo); "
            f"git status reports:\n{dirty}"
        )
    # A clean commit can still contain stale generated protocol identities.
    # Check source bytes without changing the release checkout on either host.
    run("go", "run", "./tools/wiregen", "-check")
    # Even an instant release must read and expand its checked-in editor data.
    # This gate uses the binary's embedded assets; it does not need Node.
    subprocess.run(["go", "test", "./text/emmet", "./text/snippet"], cwd=ROOT, check=True)
    goos, goarch, cgo = run("go", "env", "GOOS", "GOARCH", "CGO_ENABLED").splitlines()
    if (goos, goarch, cgo) != (target, "amd64", "1"):
        raise ValueError("source scripts/libghostty_env for this native platform; CGO_ENABLED must be 1")
    prefix = ROOT / "third_party/libghostty-vt"
    pin_source = (prefix / "GHOSTTY_PIN").read_text()
    pins = dict(re.findall(r"^(GHOSTTY_COMMIT|GHOSTTY_PATCH_BLOB)=([0-9a-f]{40})$", pin_source, re.MULTILINE))
    if len(pins) != 2:
        raise ValueError("GHOSTTY_PIN must identify the exact upstream commit and patch")
    pin = f"{pins['GHOSTTY_COMMIT']}+{pins['GHOSTTY_PATCH_BLOB']}"
    library = "ghostty-vt-static.lib" if target == "windows" else "libghostty-vt.a"
    if (prefix / ".crude-pin").read_text().strip() != pin or (prefix / ".crude-cpu").read_text().strip() != "baseline" or not (prefix / "lib" / library).is_file():
        raise ValueError("bootstrap the pinned native libghostty-vt before building")
    commit = run("git", "rev-parse", "HEAD")
    date = datetime.fromtimestamp(int(run("git", "show", "-s", "--format=%ct", "HEAD")), timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    output = Path(args.output).resolve()
    output.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="crude-release-", dir=os.environ.get("CRUDE_TEMP_DIR")) as temp:
        stage = Path(temp)
        executable = stage / ("crude.exe" if target == "windows" else "crude")
        ldflags = f"-s -w -X crude/internal/buildinfo.Version={version} -X crude/internal/buildinfo.Commit={commit} -X crude/internal/buildinfo.Date={date}"
        for name in ("LICENSE-MIT", "LICENSE-APACHE", "README.md"):
            shutil.copyfile(ROOT / name, stage / name)
        # The installer uses these for the desktop window icon and the Start
        # menu entry. They are program assets, not redistribution notices.
        shutil.copyfile(ROOT / "assets/crude-icon-512.png", stage / "crude-icon.png")
        shutil.copyfile(ROOT / "assets/crude-icon.svg", stage / "crude-icon.svg")
        shutil.copyfile(ROOT / "assets/crude-icon.ico", stage / "crude-icon.ico")
        # Crude RTL draws right-to-left scripts in the terminal window; the
        # installers register it (scripts/build_rtl_font.py builds it).
        (stage / "fonts").mkdir()
        for name in RTL_FONT_FILES:
            shutil.copyfile(ROOT / "assets/fonts" / name, stage / "fonts" / name)
        # Dependency tool is version-pinned by CI; it fails on missing notices
        # rather than silently shipping an incomplete Go dependency bundle.
        save_go_notices(stage)
        copy_embedded_notices(stage)
        (stage / "licenses/ghostty").mkdir(parents=True)
        shutil.copyfile(ROOT / "third_party/libghostty-vt/GHOSTTY-LICENSE", stage / "licenses/ghostty/LICENSE")
        shutil.copyfile(ROOT / "third_party/libghostty-vt/NATIVE-NOTICES", stage / "licenses/NATIVE-NOTICES")
        shutil.copyfile(ROOT / "NOTICE", stage / "licenses/CRUDE-NOTICE")
        shutil.copyfile(ROOT / "third_party/fastwalk/LICENSE", stage / "licenses/FASTWALK-LICENSE")
        shutil.copyfile(ROOT / "third_party/fastwalk/GO-LICENSE", stage / "licenses/FASTWALK-GO-LICENSE")
        shutil.copyfile(Path(run("go", "env", "GOROOT")) / "LICENSE", stage / "licenses/GO-LICENSE")
        (stage / "licenses/BUILD.txt").write_text(f"Crude {version}\nCommit {commit}\nDate {date}\n{run('go', 'version')}\nGhostty {pin}\n", encoding="utf-8")
        options = []
        if target == "windows":
            options = ["-overlay", str(windows_overlay(stage, windows_pins()))]
            subprocess.run(["go", "test", *options, "-count=1", "-run", "^TestPackagedSetup$",
                            "./app/internal/releaseupdate"], cwd=ROOT, check=True)
        # The browser client is embedded; a release never ships without it.
        subprocess.run(["go", "run", "./tools/webbuild"], cwd=ROOT, check=True)
        subprocess.run(["go", "build", *options, "-trimpath", "-buildvcs=true", "-ldflags", ldflags, "-o", str(executable), "."], cwd=ROOT, check=True)
        expected = f"crude {version} ({commit}; {date}; {target}/amd64)"
        actual = run(str(executable), "--version")
        if actual != expected:
            raise ValueError(f"release smoke failed: {actual!r} != {expected!r}")
        destination = package(stage, output, version, target)
        print(f"Built and smoke-tested {destination}")


def combine(args):
    """Reject missing, extra, renamed or corrupt assets before draft upload."""
    directory = Path(args.directory)
    expected = sorted(asset_name(args.version, target) for target in TARGETS) + [WINDOWS_SETUP]
    actual = sorted(path.name for path in directory.iterdir() if path.name != "SHA256SUMS")
    if actual != sorted(expected + [name + ".sha256" for name in expected]):
        raise ValueError(f"unexpected release inventory: {actual}")
    lines = []
    for name in expected:
        line = f"{sha256(directory / name)}  {name}\n"
        if (directory / (name + ".sha256")).read_text(encoding="ascii") != line:
            raise ValueError(f"artifact checksum mismatch: {name}")
        lines.append(line)
    with zipfile.ZipFile(directory / asset_name(args.version, "windows")) as archive:
        with archive.open("crude.exe") as program:
            digest = hashlib.sha256()
            while block := program.read(1024 * 1024):
                digest.update(block)
            if digest.hexdigest() != sha256(directory / WINDOWS_SETUP):
                raise ValueError("Windows setup differs from the packaged executable")
    (directory / "SHA256SUMS").write_text("".join(lines), encoding="ascii")
    print("Verified exact Linux/Windows release inventory and wrote SHA256SUMS")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    native = commands.add_parser("build")
    native.add_argument("--version", required=True)
    native.add_argument("--output", default="dist")
    native.set_defaults(function=build)
    manifest = commands.add_parser("combine")
    manifest.add_argument("--version", required=True)
    manifest.add_argument("--directory", default="dist")
    manifest.set_defaults(function=combine)
    commands.add_parser("notices", help="check the licenses of every Go dependency").set_defaults(function=check_notices)
    args = parser.parse_args()
    try:
        args.function(args)
    except (ValueError, OSError, subprocess.CalledProcessError) as error:
        parser.exit(1, f"release: {error}\n")


if __name__ == "__main__":
    main()
