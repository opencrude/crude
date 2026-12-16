"""Rebuild the embedded SVG engine only when updating the codec.

Requires Python 3.11+ and rustup with Rust 1.97.0 and wasm32-unknown-unknown.
Run `python tools/svgcodec/build.py` from the repository root.
tools/mermaidcodec/build.py builds the Mermaid engine with build() here.
"""
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import subprocess
import tarfile
import tempfile
import urllib.request


ROOT = Path(__file__).resolve().parents[2]
CODEC = ROOT / "tools/svgcodec"
SVG_HEADER = ("SVG renderer: resvg (https://github.com/linebender/resvg), math layout: katex-native and "
              "katex-rs (KaTeX ports, fonts under the SIL Open Font License), and dependencies.")
TARGET = "wasm32-unknown-unknown"
# Licenses that a crate keeps outside its package root, or leaves out.
EXTRA_LICENSES = {
    "katex-rs": [CODEC / "licenses/katex-rs.txt"],
    "katex-native": ["fonts/OFL.txt"],
    "roman-numerals-rs": [ROOT / "tools/typstcodec/licenses/roman-numerals-rs.txt"],
}


def notices(packages, root, header):
    """Include the lockfile inventory and licenses, grouping identical texts."""
    inventory = []
    texts = {}
    for package in sorted(packages, key=lambda p: p["id"]):
        if package["name"] == root:
            continue
        name = f'{package["name"]} {package["version"]}'
        license_id = package["license"]
        inventory.append(f"{name}: {license_id}")
        directory = Path(package["manifest_path"]).parent
        files = [p for p in directory.iterdir() if p.is_file()
                 and p.name.upper().startswith(("LICENSE", "LICENCE", "NOTICE", "COPYING"))]
        files += [directory / extra for extra in EXTRA_LICENSES.get(package["name"], [])]
        if "Apache-2.0" not in license_id and not files:
            raise ValueError(f"Missing license for {name}")
        for path in sorted(files):
            text = "\n".join(line.rstrip() for line in path.read_text(encoding="utf-8").splitlines()).strip()
            if text.startswith("Apache License") and "Version 2.0" in text[:120]:
                continue  # LICENSE-APACHE is already in the distribution.
            texts.setdefault(text, []).append(name)
    return "\n".join([
        header,
        "See LICENSE-APACHE for Apache-2.0. Rust standard library: https://www.rust-lang.org/policies/licenses",
        *inventory,
        *(f"\n{', '.join(names)}\n\n{text}" for text, names in texts.items()),
        "",
    ])


# katex-rs 0.3.0 drops the surd's left padding when the root holds one
# symbol, as in \sqrt\pi, so the symbol overlaps the surd. KaTeX pads any
# node. Cargo.toml patches the crate with this fixed copy.
KATEX_RS = ("katex-rs", "0.3.0", "2258545b8307484c0eb4dbe70d476a2bbe1febfcfc9defd5e92a580e8afe20c7")
KATEX_RS_FIX = (
    "src/functions/sqrt.rs",
    """    if let HtmlDomNode::DomSpan(ref mut span) = inner {
        span.style
            .insert(CssProperty::PaddingLeft, make_em(sqrt_result.advance_width));
    }
""",
    """    match inner {
        HtmlDomNode::DomSpan(ref mut span) => {
            span.style
                .insert(CssProperty::PaddingLeft, make_em(sqrt_result.advance_width));
        }
        HtmlDomNode::Symbol(ref mut symbol) => {
            symbol.style
                .insert(CssProperty::PaddingLeft, make_em(sqrt_result.advance_width));
        }
        _ => {}
    }
""",
)


def vendor_katex_rs():
    """Download the released crate, check it and apply the fix."""
    name, version, checksum = KATEX_RS
    url = f"https://static.crates.io/crates/{name}/{name}-{version}.crate"
    data = urllib.request.urlopen(url, timeout=60).read()
    if hashlib.sha256(data).hexdigest() != checksum:
        raise ValueError(f"{name} {version} does not match its checksum")
    dest = CODEC / "vendor" / name
    shutil.rmtree(dest, ignore_errors=True)
    with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as archive:
        archive.extractall(dest.parent, filter="data")
    (dest.parent / f"{name}-{version}").rename(dest)
    path, old, new = KATEX_RS_FIX
    source = (dest / path).read_text(encoding="utf-8")
    if source.count(old) != 1:
        raise ValueError(f"cannot apply the fix to {name} {path}")
    (dest / path).write_text(source.replace(old, new), encoding="utf-8")


def build(codec, header):
    """Build tools/<codec> and write its NOTICE and tui/imagepreview/<codec>.wasm.gz."""
    crate = ROOT / "tools" / codec
    with tempfile.TemporaryDirectory(dir=os.getenv("CRUDE_TEMP_DIR")) as tmp:
        env = dict(os.environ, CARGO_TARGET_DIR=tmp)
        paths = {Path.home(): "/home", ROOT: "/src", Path(tmp): "/build"}
        # Use WebAssembly SIMD, not native CPU features. This keeps tiny-skia's
        # pixel loops fast with wazero's per-loop cancellation enabled.
        flags = [f"--remap-path-prefix={src}={dest}" for src, dest in paths.items()]
        env["CARGO_ENCODED_RUSTFLAGS"] = "\x1f".join([*flags, "-Ctarget-feature=+simd128"])
        cargo = ["cargo", "+1.97"]
        subprocess.run(cargo + ["build", "--release", "--locked", "--target", TARGET],
                       env=env, cwd=crate, check=True)
        metadata = subprocess.check_output(cargo + ["metadata", "--locked", "--format-version=1",
                                                  "--filter-platform", TARGET], env=env, cwd=crate)
        licenses = notices(json.loads(metadata)["packages"], codec, header)
        data = (Path(tmp) / TARGET / f"release/{codec}.wasm").read_bytes()
        if os.fsencode(Path.home()) + b"/" in data:
            raise ValueError("The build contains a local path")
        (crate / "NOTICE").write_text(licenses, encoding="utf-8", newline="\n")
        (ROOT / f"tui/imagepreview/{codec}.wasm.gz").write_bytes(
            gzip.compress(data, compresslevel=9, mtime=0))


def main():
    vendor_katex_rs()
    build("svgcodec", SVG_HEADER)


if __name__ == "__main__":
    main()
