"""Rebuild the embedded Mermaid engine only when updating the codec.

Requires the same tools as tools/svgcodec/build.py.
Run `python tools/mermaidcodec/build.py` from the repository root.
"""
from pathlib import Path
import runpy

HEADER = ("Mermaid renderer: merman (https://github.com/Latias94/merman), "
          "a Rust port of Mermaid, and dependencies.")


def main():
    path = Path(__file__).resolve().parents[1] / "svgcodec/build.py"
    build = runpy.run_path(str(path))["build"]
    build("mermaidcodec", HEADER)


if __name__ == "__main__":
    main()
