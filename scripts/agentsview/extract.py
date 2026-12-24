#!/usr/bin/env python3
"""Build a standalone AgentsView reader module in a new directory.

    python3 scripts/agentsview/extract.py third_party/agentsview

For updates, generate into a fresh directory and review the diff. This is a
maintainer tool, not a build step or a runtime download.
"""

import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile


MODULE = "go.kenn.io/agentsview"
VERSION = "v0.51.0"  # Last release for Crude's Go 1.27.4 toolchain.
CHECKSUM = "h1:v18A4mjmd2OeLcH9WngPNArON7/jHPTQ0DWlvb26bSk="
HERE = Path(__file__).resolve().parent

# Review this boundary when bumping the pin. Copy whole runtime packages
# including other platforms' files, not just what the host compiler selects.
PACKAGES = (
    "assets", "codexcloud/mirror", "ctxio", "money", "parser", "pathutil",
    "rawpath", "shellquote", "stringutil", "timeutil", "usagefacts",
    "volumeid", "zstdframe",
)
# The readers need project identity and billing identifiers, not the pricing
# server or its separately downloaded model catalog.
FILES = (
    "LICENSE", "go.mod", "go.sum", "internal/export/project_identity.go",
    "internal/export/types.go", "internal/pricing/billing.go",
)


def go(directory, *args, capture=False):
    result = subprocess.run(
        ["go", *args], cwd=directory, env={**os.environ, "GOWORK": "off"},
        text=True, stdout=subprocess.PIPE if capture else None,
    )
    if result.returncode:
        raise SystemExit(result.stdout or result.returncode)
    return result.stdout


def extract(stage):
    # Keep module downloads out of the parent project's go.mod and go.sum.
    (stage / "go.mod").write_text(
        f"module extract.local/agentsview\n\ngo 1.27.4\n\nrequire {MODULE} {VERSION}\n",
        encoding="utf-8",
    )
    info = json.loads(go(stage, "mod", "download", "-json", MODULE, capture=True))
    if (info["Path"], info["Version"], info["Sum"]) != (MODULE, VERSION, CHECKSUM):
        raise ValueError("Unexpected AgentsView version or module checksum")
    go(stage, "mod", "verify")
    source = Path(info["Dir"])
    for name in FILES:
        target = stage / name
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(source / name, target)
    for name in PACKAGES:
        package = Path("internal") / name
        # Move the package, not its dependencies. The original module path
        # keeps all internal imports valid without rewriting import paths.
        target = stage / ("parser" if name == "parser" else package)
        target.mkdir(parents=True)
        for path in (source / package).glob("*.go"):
            if not path.name.endswith("_test.go") and path.name != "tools.go":
                shutil.copyfile(path, target / path.name)

    subprocess.run(
        ["git", "apply", "--no-index", "--unidiff-zero", "--whitespace=error", HERE / "opencode.patch"],
        cwd=stage, check=True, env={**os.environ, "GIT_CEILING_DIRECTORIES": str(stage.parent)},
    )
    shutil.copyfile(HERE / "parser_test.go.in", stage / "parser/crude_test.go")
    manifest = json.loads(go(stage, "mod", "edit", "-json", capture=True))
    tools = [f"-droptool={tool['Path']}" for tool in manifest["Tool"]]
    go(stage, "mod", "edit", "-dropignore=node_modules", *tools)
    go(stage, "mod", "tidy")
    go(stage, "test", "-mod=readonly", "-count=1", "-v", "./parser")
    (stage / "CRUDE.md").write_text(f"""# AgentsView session readers

Upstream: https://github.com/kenn-io/agentsview at `{VERSION}` (MIT; see LICENSE).
Go module checksum: `{CHECKSUM}`.

`internal/parser` moves to `parser` without import rewrites. Only the supporting
runtime packages, project identity types and billing identifiers are retained.
The app, archive database, build tools, upstream tests and pricing catalog
are omitted. The module files are pruned and `parser/crude_test.go` is local.

`scripts/agentsview/opencode.patch` retains the original OpenCode v1 tool
part on `ParsedToolCall.PartJSON`. The normalized call omits its output
and unknown metadata. Treat this field as sensitive transcript content.

Run `python3 scripts/agentsview/extract.py NEW_DIRECTORY` from Crude with
native cgo enabled. Review the diff before replacing this directory. To update,
review the pin, checksum, selected files, patch and tests first.

Use `go.kenn.io/agentsview/parser` with a local module replacement. These
readers normalize transcripts. Their output alone is not a lossless archive.
Use private, consistent snapshots for SQLite sources: read-only connections
can update shared memory. The upstream Cursor size filter and Claude saved
result truncation also make this unsuitable as the sole archival source.
""", encoding="utf-8")


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("destination", type=Path, help="new module directory")
    dest = parser.parse_args().destination.absolute()
    if dest.exists() or dest.is_symlink():
        parser.error(f"{dest} already exists; choose a fresh directory")
    with tempfile.TemporaryDirectory(dir=dest.parent, prefix=".agentsview-") as tmp:
        stage = Path(tmp) / "agentsview"
        stage.mkdir()
        extract(stage)
        stage.rename(dest)
    print(f"Extracted {MODULE}@{VERSION} to {dest}")


if __name__ == "__main__":
    main()
