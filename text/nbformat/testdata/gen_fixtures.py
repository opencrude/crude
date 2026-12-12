"""Generate the nbformat round-trip fixtures in this folder.

Run with a Python that has the official nbformat package:

    python gen_fixtures.py

The Go tests never run Python; they read the files this script writes.
Each NAME.ipynb is a notebook as a writer saved it. NAME.edited.ipynb is
the same notebook after the edits that nbformat_test.go repeats in Go,
written by the same writer.
"""

import base64
import copy
import json
import os
import struct
import zlib

import nbformat
from nbformat import v4

HERE = os.path.dirname(os.path.abspath(__file__))


def tiny_png():
    def chunk(kind, data):
        body = kind + data
        return struct.pack(">I", len(data)) + body + struct.pack(">I", zlib.crc32(body) & 0xFFFFFFFF)

    raw = b"".join(b"\x00" + bytes([x * 40, 255 - x * 40, 128] * 4) for x in range(4))
    return (
        b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", struct.pack(">IIBBBBB", 4, 4, 8, 2, 0, 0, 0))
        + chunk(b"IDAT", zlib.compress(raw))
        + chunk(b"IEND", b"")
    )


PNG = base64.b64encode(tiny_png()).decode("ascii")

TRACEBACK = [
    "\u001b[0;31m---------------------------------------------------------------------------\u001b[0m",
    "\u001b[0;31mZeroDivisionError\u001b[0m                         Traceback (most recent call last)",
    "Cell \u001b[0;32mIn[3], line 1\u001b[0m\n\u001b[0;32m----> 1\u001b[0m \u001b[38;5;241m1\u001b[39m\u001b[38;5;241m/\u001b[39m\u001b[38;5;241m0\u001b[39m\n",
    "\u001b[0;31mZeroDivisionError\u001b[0m: division by zero",
]

PLOTLY = {
    "data": [{"type": "scatter", "x": [1, 2, 3], "y": [1.5, 2.25, 3.0], "name": "série"}],
    "layout": {"title": {"text": "Plot é 世界"}, "height": 300, "template": {"layout": {"font": {"size": 12.5}}}},
    "config": {"responsive": True, "scrollZoom": False, "nothing": None},
}

# IOPub message contents appended to a cell by the edit tests (protocol 5.x).
MESSAGES = [
    {"msg_type": "stream", "content": {"name": "stdout", "text": "loading\ndone é\n"}},
    {
        "msg_type": "display_data",
        "content": {
            "data": {"image/png": PNG + "\n", "text/plain": "<Figure size 640x480 with 1 Axes>"},
            "metadata": {"image/png": {"width": 4, "height": 4}},
            "transient": {"display_id": "disp-1"},
        },
    },
    {
        "msg_type": "execute_result",
        "content": {
            "execution_count": 7,
            "data": {
                "text/plain": "{'b': 1.5,\n 'a': [1, 2.0]}",
                "text/html": "<b>bold</b>\n<i>世界</i>\n",
                "application/json": {"b": 1.5, "a": [1, 2.0], "z": {"nested": [True, None]}},
                "application/vnd.plotly.v1+json": PLOTLY,
            },
            "metadata": {},
        },
    },
    {"msg_type": "stream", "content": {"name": "stderr", "text": "warning: x\n"}},
    {
        "msg_type": "error",
        "content": {"ename": "ZeroDivisionError", "evalue": "division by zero", "traceback": TRACEBACK},
    },
]

EDITED_SOURCE = "first\nsecond\r\nthird\rfourth fifth\fsix\x1cseven\n\nlast é"


def rich_notebook(minor, with_ids):
    cells = []

    def add(cell):
        if not with_ids:
            cell.pop("id", None)
        cells.append(cell)

    add(v4.new_markdown_cell("# Title é\n\nSome *markdown* with `code` and a 世界 \U0001F600."))
    c = v4.new_code_cell("import math\nprint('héllo')\nprint('err', file=__import__('sys').stderr)\n", execution_count=1)
    c.outputs = [
        v4.new_output("stream", name="stdout", text="héllo\nprogress 100%\n"),
        v4.new_output("stream", name="stderr", text="err\n"),
    ]
    add(c)
    c = v4.new_code_cell("{'a': 1.0, 'b': [1, 2]}", execution_count=2)
    c.outputs = [
        v4.new_output(
            "execute_result",
            execution_count=2,
            data={
                "text/plain": "{'a': 1.0,\n 'b': [1, 2]}",
                "text/html": "<table>\n<tr><td>1.0</td></tr>\n</table>",
                "application/json": {"a": 1.0, "b": [1, 2], "c": {"deep": [1e100, -0.5, 3]}},
            },
            metadata={"application/json": {"expanded": False, "root": "root"}},
        )
    ]
    c.metadata = {"tags": ["parameters"], "scrolled": True, "jupyter": {"source_hidden": False}}
    add(c)
    c = v4.new_code_cell("plt.plot([1, 2, 3])", execution_count=None)
    c.outputs = [
        v4.new_output(
            "display_data",
            data={"image/png": PNG + "\n", "text/plain": "<Figure size 640x480 with 1 Axes>"},
            metadata={"image/png": {"width": 4, "height": 4}, "needs_background": "light"},
        ),
        v4.new_output("display_data", data={"application/vnd.plotly.v1+json": PLOTLY, "text/html": "<div>plot</div>"}),
    ]
    add(c)
    c = v4.new_code_cell("1/0", execution_count=3)
    c.outputs = [v4.new_output("error", ename="ZeroDivisionError", evalue="division by zero", traceback=TRACEBACK)]
    add(c)
    c = v4.new_markdown_cell("![pic](attachment:pic.png)\nText with tab\tand \"quotes\" and \\backslash")
    c.attachments = {"pic.png": {"image/png": PNG}, "notes.txt": {"text/plain": "line 1\nline 2\n"}}
    add(c)
    add(v4.new_raw_cell("raw \\LaTeX{} block\n", metadata={"raw_mimetype": "text/latex"}))
    add(v4.new_code_cell(""))
    c = v4.new_code_cell("x = 1\r\ny = 2\r\n", execution_count=4)
    add(c)
    nb = v4.new_notebook(cells=cells)
    nb.nbformat_minor = minor
    if not with_ids:
        for cell in nb.cells:
            cell.pop("id", None)
    nb.metadata = {
        "kernelspec": {"display_name": "Python 3 (ipykernel)", "language": "python", "name": "python3"},
        "language_info": {
            "codemirror_mode": {"name": "ipython", "version": 3},
            "file_extension": ".py",
            "mimetype": "text/x-python",
            "name": "python",
            "nbconvert_exporter": "python",
            "pygments_lexer": "ipython3",
            "version": "3.12.1",
        },
        "widgets": {"application/vnd.jupyter.widget-state+json": {"state": {}, "version_major": 2, "version_minor": 0}},
    }
    return nb


def unknown_parts(nb):
    nb = copy.deepcopy(nb)
    nb["x_extra"] = {"keep": [1.0, 2.50, "s"], "n": None}
    nb.cells[1]["x_custom"] = {"a": 1}
    nb.cells[1].outputs.append({"output_type": "x_widget", "payload": {"k": 1.0}, "extra": [True, False]})
    nb.cells[3].outputs[0].data["application/x-unknown"] = {"anything": [1, "two"]}
    nb.cells[3].outputs[0].data["image/x-custom"] = ["line\n", "two"]
    nb.cells.append({"cell_type": "x_future", "id": "future01", "metadata": {}, "source": ["?"], "blob": 1})
    return nbformat.from_dict(nb)


def apply_edits(nb, with_id_cell):
    """Edits mirrored in nbformat_test.go (TestEditsMatchPython)."""
    nb = copy.deepcopy(nb)
    nb.cells[0].source = EDITED_SOURCE
    nb.cells[2].metadata["tags"] = ["parameters", "x"]
    del nb.cells[7]  # the empty code cell
    nb.cells.insert(1, v4.new_markdown_cell("inserted"))
    if with_id_cell:
        nb.cells[1]["id"] = "fixed123"
    else:
        nb.cells[1].pop("id", None)
    target = nb.cells[2]
    for m in MESSAGES:
        target.outputs.append(v4.output_from_msg({"header": {"msg_type": m["msg_type"]}, "content": copy.deepcopy(m["content"])}))
    target.execution_count = 7
    nb.metadata["kernelspec"] = {"display_name": "Julia 1.10", "language": "julia", "name": "julia-1.10"}
    return nb


def nbwrites(nb, **kw):
    """Like nbformat.write to a file, which adds the final newline."""
    return nbformat.writes(nb, **kw) + "\n"


def write(name, text):
    with open(os.path.join(HERE, name), "w", encoding="utf-8", newline="") as f:
        f.write(text)


def json_text(nb, **kw):
    """nbformat-like JSON for notebooks the validator would reject."""
    nb = nbformat.v4.rwbase.split_lines(nbformat.from_dict(copy.deepcopy(nb)))
    return json.dumps(nb, sort_keys=True, indent=1, ensure_ascii=False) + "\n"


def colab_order(nb):
    """Rebuild a notebook with Colab-like insertion key order."""
    def cell(c):
        out = {"cell_type": c["cell_type"], "source": c["source"], "metadata": c["metadata"]}
        if "id" in c:
            out["id"] = c["id"]
        if c["cell_type"] == "code":
            out["execution_count"] = c["execution_count"]
            out["outputs"] = c["outputs"]
        if "attachments" in c:
            out["attachments"] = c["attachments"]
        return out

    return {
        "nbformat": nb["nbformat"],
        "nbformat_minor": nb["nbformat_minor"],
        "metadata": {"colab": {"provenance": []}, "kernelspec": nb["metadata"]["kernelspec"]},
        "cells": [cell(c) for c in nb["cells"]],
    }


def main():
    rich45 = rich_notebook(5, True)
    rich44 = rich_notebook(4, False)
    write("py45_rich.ipynb", nbwrites(rich45))
    write("py45_rich.edited.ipynb", nbwrites(apply_edits(rich45, True)))
    # The plain v4 JSON writer (used by nbformat.writes after validation)
    # writes these 4.4 notebooks without cell ids.
    write("py44_noids.ipynb", v4.writes(rich44) + "\n")
    write("py44_noids.edited.ipynb", v4.writes(apply_edits(rich44, False)) + "\n")
    write("py45_ascii.ipynb", nbwrites(rich45, ensure_ascii=True))
    write("py45_ascii.edited.ipynb", nbwrites(apply_edits(rich45, True), ensure_ascii=True))
    write("py45_unknown.ipynb", json_text(unknown_parts(rich45)))
    write("py45_unknown.edited.ipynb", json_text(apply_edits(unknown_parts(rich45), True)))

    small = v4.new_notebook(cells=[v4.new_code_cell("print(1)", execution_count=1), v4.new_markdown_cell("hi é")])
    small.cells[0].outputs = [v4.new_output("stream", name="stdout", text="1\n")]
    small.metadata = {"kernelspec": {"display_name": "Python 3", "language": "python", "name": "python3"}}
    write("py45_small.ipynb", nbwrites(small))

    # Other writers' styles: 2-space unsorted (Colab-like, no final newline),
    # tabs, compact with escaped non-ASCII, CRLF, and single-string text.
    colab = nbformat.v4.rwbase.split_lines(copy.deepcopy(rich45))
    colab = colab_order(colab)
    write("colab_2space.ipynb", json.dumps(colab, indent=2, ensure_ascii=False))
    colab_edit = copy.deepcopy(colab)
    colab_edit["cells"][0]["source"] = EDITED_SOURCE.splitlines(True)
    colab_edit["cells"][2]["metadata"]["tags"] = ["parameters", "x"]
    del colab_edit["cells"][7]
    write("colab_2space.edited.ipynb", json.dumps(colab_edit, indent=2, ensure_ascii=False))

    split45 = nbformat.v4.rwbase.split_lines(copy.deepcopy(rich45))
    write("tabs.ipynb", json.dumps(split45, sort_keys=True, indent="\t", ensure_ascii=False) + "\n")
    write("compact_ascii.ipynb", json.dumps(split45, sort_keys=True))
    write("crlf.ipynb", nbwrites(rich45).replace("\n", "\r\n"))
    write("crlf.edited.ipynb", nbwrites(apply_edits(rich45, True)).replace("\n", "\r\n"))

    strings_nb = copy.deepcopy(rich45)  # rejoined: every multiline value is one string
    write("strings.ipynb", json.dumps(strings_nb, sort_keys=True, indent=1, ensure_ascii=False) + "\n")
    write("strings.edited.ipynb", json.dumps(apply_edits(strings_nb, True), sort_keys=True, indent=1, ensure_ascii=False) + "\n")

    with open(os.path.join(HERE, "messages.json"), "w", encoding="utf-8") as f:
        json.dump({"messages": MESSAGES, "edited_source": EDITED_SOURCE}, f, indent=1, ensure_ascii=True)
        f.write("\n")


if __name__ == "__main__":
    main()
