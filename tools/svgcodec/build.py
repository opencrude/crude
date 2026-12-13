"""Rebuild the embedded SVG engine only when updating the codec.

Requires Python 3.11+ and rustup with Rust 1.93.1 and wasm32-unknown-unknown.
Run `python tools/svgcodec/build.py` from the repository root.
"""
import gzip
import json
import os
from pathlib import Path
import subprocess
import tempfile


ROOT = Path(__file__).resolve().parents[2]
CODEC = ROOT / "tools/svgcodec"
TARGET = "wasm32-unknown-unknown"


def notices(packages):
    """Include the lockfile inventory and licenses, grouping identical texts."""
    inventory = []
    texts = {}
    for package in sorted(packages, key=lambda p: p["id"]):
        if not package["source"]:
            continue
        name = f'{package["name"]} {package["version"]}'
        license_id = package["license"]
        inventory.append(f"{name}: {license_id}")
        directory = Path(package["manifest_path"]).parent
        files = [p for p in directory.iterdir() if p.is_file()
                 and p.name.upper().startswith(("LICENSE", "NOTICE", "COPYING"))]
        if "Apache-2.0" not in license_id and not files:
            raise ValueError(f"Missing license for {name}")
        for path in sorted(files):
            text = "\n".join(line.rstrip() for line in path.read_text(encoding="utf-8").splitlines()).strip()
            if text.startswith("Apache License") and "Version 2.0" in text[:120]:
                continue  # LICENSE-APACHE is already in the distribution.
            texts.setdefault(text, []).append(name)
    return "\n".join([
        "SVG renderer: resvg (https://github.com/linebender/resvg) and dependencies.",
        "See LICENSE-APACHE for Apache-2.0. Rust standard library: https://www.rust-lang.org/policies/licenses",
        *inventory,
        *(f"\n{', '.join(names)}\n\n{text}" for text, names in texts.items()),
        "",
    ])


def main():
    with tempfile.TemporaryDirectory(dir=os.getenv("CRUDE_TEMP_DIR")) as tmp:
        env = dict(os.environ, CARGO_TARGET_DIR=tmp)
        paths = {Path.home(): "/home", ROOT: "/src", Path(tmp): "/build"}
        # Use WebAssembly SIMD, not native CPU features. This keeps tiny-skia's
        # pixel loops fast with wazero's per-loop cancellation enabled.
        flags = [f"--remap-path-prefix={src}={dest}" for src, dest in paths.items()]
        env["CARGO_ENCODED_RUSTFLAGS"] = "\x1f".join([*flags, "-Ctarget-feature=+simd128"])
        cargo = ["cargo", "+1.93"]
        subprocess.run(cargo + ["build", "--release", "--locked", "--target", TARGET],
                       env=env, cwd=CODEC, check=True)
        metadata = subprocess.check_output(cargo + ["metadata", "--locked", "--format-version=1",
                                                  "--filter-platform", TARGET], env=env, cwd=CODEC)
        licenses = notices(json.loads(metadata)["packages"])
        data = (Path(tmp) / TARGET / "release/svgcodec.wasm").read_bytes()
        if os.fsencode(Path.home()) in data:
            raise ValueError("The build contains a local path")
        (CODEC / "NOTICE").write_text(licenses, encoding="utf-8", newline="\n")
        (ROOT / "tui/imagepreview/svgcodec.wasm.gz").write_bytes(
            gzip.compress(data, compresslevel=9, mtime=0))


if __name__ == "__main__":
    main()
