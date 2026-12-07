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


if __name__ == "__main__":
    unittest.main()
