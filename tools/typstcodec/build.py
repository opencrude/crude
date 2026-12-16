"""Rebuild the embedded Typst engine only when updating the codec.

Requires the same tools as tools/svgcodec/build.py.
Run `python tools/typstcodec/build.py` from the repository root.
"""
import importlib.util
from pathlib import Path

HEADER = ("Typst renderer: typst (https://github.com/typst/typst), its bundled fonts "
          "(Libertinus Serif, New Computer Modern Math and DejaVu Sans Mono, under the "
          "SIL Open Font License and the Bitstream Vera license), and dependencies.")


def main():
    path = Path(__file__).resolve().parents[1] / "svgcodec/build.py"
    spec = importlib.util.spec_from_file_location("svgcodec_build", path)
    shared = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(shared)
    shared.build("typstcodec", HEADER)


if __name__ == "__main__":
    main()
