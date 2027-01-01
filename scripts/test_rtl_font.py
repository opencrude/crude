#!/usr/bin/env python3
# /// script
# requires-python = ">=3.11"
# dependencies = ["fonttools==4.63.0"]
# ///
# pyright: reportMissingImports=false
"""Check the shipped faces on Crude's one-glyph-per-cell grid."""

from pathlib import Path
import unicodedata
import unittest

from fontTools.pens.boundsPen import BoundsPen
from fontTools.pens.pointInsidePen import PointInsidePen
from fontTools.pens.recordingPen import DecomposingRecordingPen
from fontTools.ttLib import TTFont


FONTS = Path(__file__).resolve().parent.parent / "assets" / "fonts"
CELL = 1233
# The symbols, as scripts/build_rtl_font.py lays them out.
LOGO_BASE, AWAY_BASE, LOGO_COUNT = 0x10D000, 0x10D100, 32
BAR_BASE = 0x10E000
GRID, CENTER = 0.6 * 2048, 0.35 * 2048  # the terminal cell and the middle of its row
LETTERS = "ءآأؤإئابةتثجحخدذرزسشصضطظعغفقكلمنهوىيپچژکگیۀ"
DIGITS = "۰۱۲۳۴۵۶۷۸۹٠١٢٣٤٥٦٧٨٩"


def letter_cells():
    """Enumerate nominal, isolated and joined cells for whole passages."""
    for char in LETTERS + DIGITS:
        yield ord(char), False, False
    for code in range(0xFB50, 0xFEFD):
        tag, _, base = unicodedata.decomposition(chr(code)).partition(" ")
        if len(base) == 4 and chr(int(base, 16)) in LETTERS:
            yield code, tag in ("<initial>", "<medial>"), tag in ("<final>", "<medial>")


def outline(glyphs, glyph):
    pen = DecomposingRecordingPen(glyphs)
    glyphs[glyph].draw(pen)
    return pen.value


class RTLFontTests(unittest.TestCase):
    def test_script_coverage_and_cell_size(self):
        for style, weight in (("Regular", 400), ("Bold", 700)):
            with self.subTest(style=style), TTFont(FONTS / f"CrudeRTL-{style}.ttf") as font:
                cmap = font.getBestCmap()
                if cmap is None:
                    self.fail("Font has no Unicode character map.")
                glyphs = font.getGlyphSet()
                self.assertEqual(font["name"].getDebugName(1), "Crude RTL")
                self.assertEqual(getattr(font["OS/2"], "usWeightClass"), weight)
                self.assertEqual(getattr(font["head"], "unitsPerEm"), 2048)
                self.assertNotIn(ord("M"), cmap)
                self.assertNotIn(ord("1"), cmap)
                self.assertNotIn("GSUB", font)
                self.assertNotIn("kern", font)
                self.assertIn("GPOS", font)
                for code in (*map(ord, "שׁלוםאבכת"), *(code for code, _, _ in letter_cells())):
                    with self.subTest(code=f"U+{code:04X}"):
                        self.assertIn(code, cmap)
                        if code != 0x05C1:  # Hebrew shin dot
                            self.assertEqual(font["hmtx"][cmap[code]][0], CELL)
                for persian, arabic in zip("کی۴۵۶", "كي٤٥٦"):
                    self.assertNotEqual(outline(glyphs, cmap[ord(persian)]),
                                        outline(glyphs, cmap[ord(arabic)]))

    def test_joining_outlines_touch_only_the_right_edges(self):
        for style, stroke in (("Regular", 184), ("Bold", 225)):
            with TTFont(FONTS / f"CrudeRTL-{style}.ttf") as font:
                cmap = font.getBestCmap()
                if cmap is None:
                    self.fail("Font has no Unicode character map.")
                glyphs = font.getGlyphSet()
                for code, joins_left, joins_right in letter_cells():
                    with self.subTest(style=style, code=f"U+{code:04X}"):
                        glyph = glyphs[cmap[code]]
                        bounds = BoundsPen(glyphs)
                        glyph.draw(bounds)
                        left, bottom, right, top = bounds.bounds
                        self.assertGreaterEqual(bottom, getattr(font["hhea"], "descent"))
                        self.assertLessEqual(top, getattr(font["hhea"], "ascent"))
                        for joins, edge, bound in (
                            (joins_left, -2.5, left),
                            (joins_right, CELL + 2.5, CELL - right),
                        ):
                            if not joins:
                                self.assertGreaterEqual(bound, 24)
                                continue
                            # Compare actual ink at the seam with the baseline
                            # stroke of a neighbor such as Arabic tatweel.
                            for y in (30.5, stroke / 2, stroke - 30.5):
                                ink = PointInsidePen(glyphs, (edge, y))
                                glyph.draw(ink)
                                self.assertTrue(ink.getResult(), (edge, y))

    def test_symbols_take_one_cell(self):
        codes = [base + i for base in (LOGO_BASE, AWAY_BASE) for i in range(LOGO_COUNT * 2)] + [BAR_BASE + i for i in range(22)]
        for style in ("Regular", "Bold"):
            with TTFont(FONTS / f"CrudeRTL-{style}.ttf") as font:
                cmap = font.getBestCmap() or {}
                for code in codes:
                    with self.subTest(style=style, code=f"U+{code:04X}"):
                        self.assertIn(code, cmap)
                        self.assertEqual(font["hmtx"][cmap[code]][0], CELL)

    def test_scrollbar_thumbs_join_and_end_round(self):
        # A joined side has ink past the edge of the cell, because terminals
        # round the cell to whole pixels. A free side ends inside the cell, and
        # its ink there is narrower than the thumb.
        half_row = 0.66 * 2048  # half a row of JetBrains Mono
        for style in ("Regular", "Bold"):
            with TTFont(FONTS / f"CrudeRTL-{style}.ttf") as font:
                cmap = font.getBestCmap() or {}
                glyphs = font.getGlyphSet()

                def ink(code, along, across, horizontal):
                    point = (along, CENTER + across) if horizontal else (GRID / 2 + across, along)
                    pen = PointInsidePen(glyphs, point)
                    glyphs[cmap[code]].draw(pen)
                    return pen.getResult()

                for horizontal in (0, 1):
                    middle, half = (GRID / 2, GRID / 2) if horizontal else (CENTER, half_row)
                    for weight, width in enumerate((0.18, 0.30)):
                        side = width * 2048 / 2 - 12
                        for part, (start, end) in enumerate(((1, 0), (0, 0), (0, 1), (1, 1))):
                            code = BAR_BASE + horizontal * 8 + weight * 4 + part
                            with self.subTest(style=style, code=f"U+{code:04X}"):
                                self.assertTrue(ink(code, middle, side, horizontal))
                                self.assertTrue(ink(code, middle, -side, horizontal))
                                # A horizontal start is left; a vertical one is high.
                                for free, way in ((start, -1 if horizontal else 1), (end, 1 if horizontal else -1)):
                                    edge = middle + way * half
                                    self.assertEqual(ink(code, edge + way * 8, 0, horizontal), not free)
                                    self.assertEqual(ink(code, edge - way * 8, side, horizontal), not free)
                for along in (-20, GRID / 2, GRID + 20):
                    self.assertTrue(ink(BAR_BASE + 16, along, 0, 1))


if __name__ == "__main__":
    unittest.main()
