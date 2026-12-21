"""Rebuild the embedded Typst engine only when updating the codec.

Requires the same tools as tools/svgcodec/build.py.
Run `python tools/typstcodec/build.py` from the repository root.
"""
from pathlib import Path
import runpy

HEADER = ("Typst renderer: typst (https://github.com/typst/typst), its bundled fonts "
          "(Libertinus Serif, New Computer Modern Math and DejaVu Sans Mono, under the "
          "SIL Open Font License and the Bitstream Vera license), and dependencies.")


def main():
    path = Path(__file__).resolve().parents[1] / "svgcodec/build.py"
    build = runpy.run_path(str(path))["build"]
    build("typstcodec", HEADER)


if __name__ == "__main__":
    main()
