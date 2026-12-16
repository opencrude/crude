"""Rebuild the embedded Mermaid engine only when updating the codec.

Requires the same tools as tools/svgcodec/build.py.
Run `python tools/mermaidcodec/build.py` from the repository root.
"""
import importlib.util
from pathlib import Path

HEADER = ("Mermaid renderer: merman (https://github.com/Latias94/merman), "
          "a Rust port of Mermaid, and dependencies.")


def main():
    path = Path(__file__).resolve().parents[1] / "svgcodec/build.py"
    spec = importlib.util.spec_from_file_location("svgcodec_build", path)
    shared = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(shared)
    shared.build("mermaidcodec", HEADER)


if __name__ == "__main__":
    main()
