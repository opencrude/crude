#!/usr/bin/env python3
# /// script
# requires-python = ">=3.11"
# dependencies = ["fonttools==4.63.0"]
# ///
# pyright: reportMissingImports=false
"""Check the shipped faces on Crude's one-glyph-per-cell grid."""

from pathlib import Path
import math
import unicodedata
import unittest

from fontTools.pens.boundsPen import BoundsPen
from fontTools.pens.pointInsidePen import PointInsidePen
from fontTools.pens.recordingPen import DecomposingRecordingPen
from fontTools.ttLib import TTFont


FONTS = Path(__file__).resolve().parent.parent / "assets" / "fonts"
CELL = 1233
# The Errand usage ring, as scripts/build_rtl_font.py lays it out.
RING_BASE, RING_STRIDE = 0x10C000, 128
RING_GRID = 0.6 * 2048  # the terminal cell
RING_CENTER, RING_RADIUS = 0.35 * 2048, (0.576 - 0.10 / 2) * 2048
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

    def test_ring_cells_cover_every_percent_and_join(self):
        # Where the ring's track crosses a cell edge, ink must reach past the
        # edge on both sides, so a terminal that rounds the cell width to whole
        # pixels still draws one closed circle.
        dx = RING_GRID / 2
        dy = math.sqrt(RING_RADIUS ** 2 - dx ** 2)
        crossings = (RING_CENTER + dy, RING_CENTER - dy)
        for style in ("Regular", "Bold"):
            with TTFont(FONTS / f"CrudeRTL-{style}.ttf") as font:
                cmap = font.getBestCmap()
                if cmap is None:
                    self.fail("Font has no Unicode character map.")
                glyphs = font.getGlyphSet()
                ascent, descent = getattr(font["hhea"], "ascent"), getattr(font["hhea"], "descent")
                for star in (0, 1):
                    for percent in range(101):
                        names = [cmap.get(RING_BASE + (star * 3 + cell) * RING_STRIDE + percent) for cell in range(3)]
                        with self.subTest(style=style, star=star, percent=percent):
                            self.assertNotIn(None, names)
                            for name in names:
                                self.assertEqual(font["hmtx"][name][0], CELL)
                                bounds = BoundsPen(glyphs)
                                glyphs[name].draw(bounds)
                                _, bottom, _, top = bounds.bounds
                                self.assertGreaterEqual(bottom, descent)
                                self.assertLessEqual(top, ascent)
                            for left, right in ((names[0], names[1]), (names[1], names[2])):
                                for y in crossings:
                                    for name, x in ((left, RING_GRID - 1), (left, RING_GRID + 20), (right, 1), (right, -20)):
                                        ink = PointInsidePen(glyphs, (x, y))
                                        glyphs[name].draw(ink)
                                        self.assertTrue(ink.getResult(), (name, x, y))


if __name__ == "__main__":
    unittest.main()
