"""Reproduce the offline Typst packages and redistribution material (Python 3.11+).

Run python3 tools/typstcodec/packages.py [directory-of-original-archives].
The first three MIT-0 charged-ieee releases predate contextual heading counters and
paragraph spacing. Port only those two APIs; do not change document source
or silently resolve an import to a newer version.
"""
import gzip
import hashlib
import io
from pathlib import Path
import sys
import tarfile
import tomllib
import urllib.request


HERE = Path(__file__).resolve().parent
OUT = HERE.parents[1] / "tui/imagepreview/typstpackages"
REGISTRY = "https://packages.typst.org/preview/"
CETZ = {
    "0.4.2": ("a696e0afc4b191bf8403433143a73da8907cb6bc", "d4f2adec6387d64bfd1201673ebd93ef68b12109ae43ba2e1510f42f66dfc8c0"),
    "0.5.2": ("40714e2f939be64206eaf86d7f5e45e054b05333", "9a98a5fc161b1dc5912c6ffc7b0d91bfe846fa9fced6b2d8a4304f6677a99d8a"),
    "0.5.3": ("d2bbfa8b3483835a07d38b8cfadda02bbe999de8", "a591795bfb9ec5125dac13783ea39bf49587c1212525f6c6e82ef976369093d0"),
}


def verified(name, digest, url):
    if len(sys.argv) > 1:
        data = (Path(sys.argv[1]) / name).read_bytes()
    else:
        with urllib.request.urlopen(url, timeout=60) as response:
            data = response.read()
    if hashlib.sha256(data).hexdigest() != digest:
        raise ValueError(f"Unexpected checksum for {name}")
    return data


def add(dst, name, data):
    entry = tarfile.TarInfo(name)
    entry.size = len(data)
    dst.addfile(entry, io.BytesIO(data))


def read_member(archive: tarfile.TarFile, member: str | tarfile.TarInfo) -> bytes:
    stream = archive.extractfile(member)
    if stream is None:
        raise ValueError(f"Expected a file in the package: {member}")
    with stream:
        return stream.read()


def update_legacy(data):
    buf = io.BytesIO()
    with tarfile.open(fileobj=io.BytesIO(data)) as src, tarfile.open(fileobj=buf, mode="w") as dst:
        for item in src:
            if not item.isfile():
                continue
            body = read_member(src, item)
            if item.name == "lib.typ":
                for old, new in [
                    (b"show par: set block(spacing:", b"set par(spacing:"),
                    (b"show heading: it => locate(loc => {", b"show heading: it => context {"),
                    (b"counter(heading).at(loc)", b"counter(heading).get()"),
                    (b"\n  })\n", b"\n  }\n"),
                ]:
                    if body.count(old) != 1:
                        raise ValueError(f"Unexpected charged-ieee source: {old!r}")
                    body = body.replace(old, new)
            add(dst, item.name, body)
    return gzip.compress(buf.getvalue(), compresslevel=9, mtime=0)


def sources(packages):
    """Include the LGPL libraries as source and the pinned Rust plugin build inputs."""
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w") as dst:
        for name, data in packages.items():
            if name.startswith("cetz-"):
                add(dst, name, data)
        for version, (commit, digest) in CETZ.items():
            archive = verified(f"cetz-{version}-src.tar.gz", digest,
                               f"https://codeload.github.com/cetz-package/cetz/tar.gz/{commit}")
            with tarfile.open(fileobj=io.BytesIO(archive)) as src:
                for item in src:
                    path = item.name.removeprefix(f"cetz-{commit}/")
                    if item.isfile() and (path.startswith("cetz-core/") or path in ("LICENSE", "justfile", "README.md")):
                        add(dst, f"cetz-{version}/{path}", read_member(src, item))
    return gzip.compress(buf.getvalue(), compresslevel=9, mtime=0)


def main():
    packages, licenses = {}, {}
    for line in (HERE / "packages.sha256").read_text().splitlines():
        digest, name = line.split()
        data = verified(name, digest, REGISTRY + name)
        with tarfile.open(fileobj=io.BytesIO(data)) as archive:
            meta = tomllib.loads(read_member(archive, "typst.toml").decode())["package"]
            if name != f"{meta['name']}-{meta['version']}.tar.gz" or name in packages:
                raise ValueError(f"Unexpected or duplicate package: {name}")
            notices = [m for m in archive if m.isfile() and "LICENSE" in m.name and "/" not in m.name]
            if not notices:
                raise ValueError(f"No license for {name}")
            for entry in notices:
                text = read_member(archive, entry).decode().replace("\r\n", "\n").strip()
                licenses.setdefault(text, []).append(f"{name} ({meta['license']}) / {entry.name}")
        if meta["name"] == "charged-ieee" and meta["version"] in ("0.1.0", "0.1.1", "0.1.2"):
            data = update_legacy(data)
        packages[name] = data

    gpl = verified("GPL-3.0.txt", "3972dc9744f6499f0f9b2dbf76696f2ae7ad8af9b23dde66d6af86c9dfb36986",
                   "https://www.gnu.org/licenses/gpl-3.0.txt")
    licenses[gpl.decode().strip()] = ["GNU GPL v3, incorporated by the GNU LGPL v3"]
    text = [f"Typst packages from {REGISTRY}",
            "The original archives include their licenses. See packages.sha256 for exact source pins.",
            "charged-ieee 0.1.0–0.1.2: heading counters and paragraph spacing updated for Typst 0.15.",
            "CeTZ and CeTZ Plot are independent, unmodified LGPL libraries. See CETZ-SOURCES.tar.gz",
            "for their sources and plugin build files. Rebuild Crude with replacement package archives",
            "in tui/imagepreview/typstpackages. CeTZ upstream: https://github.com/cetz-package/cetz"]
    for license_text, names in licenses.items():
        text.extend(["", *names, "", license_text])
    source_bundle = sources(packages)
    OUT.mkdir(exist_ok=True)
    extra = {p.name for p in OUT.glob("*.tar.gz")} - packages.keys()
    if extra:
        raise ValueError(f"Unpinned package archives: {extra}")
    for name, data in packages.items():
        (OUT / name).write_bytes(data)
    (HERE / "PACKAGE-NOTICES").write_text("\n".join(text) + "\n", encoding="utf-8", newline="\n")
    (HERE / "CETZ-SOURCES.tar.gz").write_bytes(source_bundle)


if __name__ == "__main__":
    main()
