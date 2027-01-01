#!/usr/bin/env python3
# /// script
# requires-python = ">=3.11"
# dependencies = ["fonttools==4.63.0", "skia-pathops==0.9.2"]
# ///
# uv installs the pinned font build dependencies from the metadata above.
# pyright: reportMissingImports=false
"""Build Crude RTL, the right-to-left fallback font of Crude's terminal window.

Crude arranges Arabic, Persian and Hebrew text itself and sends the terminal
one glyph per cell; Arabic letters arrive as Unicode presentation forms
(docs/reference/bidi.md). A terminal draws them well only with a font whose
glyphs fill the cell, join at the cell edges and are never combined again by
the font: a ligature over two cells turns the visual pair alef-final,
lam-initial of "ال" into "لا".

Crude RTL uses a coherent Vazir Code alphabet for Persian and Arabic on the
DejaVu Sans Mono grid (0.6 em, like JetBrains Mono). DejaVu keeps the Hebrew
glyphs, marks, and extended Arabic coverage. Only outlines are imported from
Vazir Code; no substitution tables or Latin glyphs enter the fallback.

Crude RTL also carries Crude's own symbols in private-use code points. Crude
paints them only when it knows that the terminal uses this font
(tui/fileicons). They are:

- the logos of the agents and services that a person can sign in to, and the
  drop of Crude, from the drawings in scripts/agent_logos. Each one is two
  cells wide. Each has a second drawing with an arrow in its corner, for a chat
  that comes from that program.
- the controls: scrollbar thumbs with round ends, a horizontal track in the
  middle of the thumb, the line of a meter, the gap between two panels, and the
  corners of a filled row. Unicode has no character for them.

Usage:
    uv run scripts/build_rtl_font.py [--source dejavu.zip] [--vazir-source vazir.zip]

When a local archive is not given, downloads and checks the pinned source.
Writes the two Crude RTL faces and their upstream licenses to assets/fonts.
"""

import argparse
import hashlib
import io
import sys
import unicodedata
import urllib.request
import zipfile
from copy import deepcopy
from pathlib import Path

import pathops
from fontTools import subset
from fontTools.pens.cu2quPen import Cu2QuPen
from fontTools.pens.recordingPen import DecomposingRecordingPen
from fontTools.pens.transformPen import TransformPen
from fontTools.pens.ttGlyphPen import TTGlyphPen
from fontTools.svgLib.path import SVGPath
from fontTools.ttLib import TTFont
from fontTools.ttLib.tables._c_m_a_p import CmapSubtable

ROOT = Path(__file__).resolve().parent.parent
OUT = ROOT / "assets" / "fonts"
SOURCE_URL = "https://github.com/dejavu-fonts/dejavu-fonts/releases/download/version_2_37/dejavu-fonts-ttf-2.37.zip"
SOURCE_SHA256 = "7576310b219e04159d35ff61dd4a4ec4cdba4f35c00e002a136f00e96a908b0a"
SOURCE_DIR = "dejavu-fonts-ttf-2.37/"
VAZIR_URL = "https://codeload.github.com/rastikerdar/vazir-code-font/zip/refs/tags/v1.1.2"
VAZIR_SHA256 = "11bcd74b75a308d48253d56c4b377c7492ec48009a9ff87f68d16c8b17a5a31b"
VAZIR_DIR = "vazir-code-font-1.1.2/"
VAZIR_FACE = "dist/Without-Latin/Vazir-Code-Hack-WOL.ttf"
DESCRIPTION = "Build Crude RTL, the right-to-left fallback font of Crude's terminal window."
FAMILY = "Crude RTL"
REVISION = 9.00
VERSION = f"Version {REVISION:.2f}"

# Right-to-left scripts the font carries.
HEBREW = [(0x0590, 0x05FF), (0xFB1D, 0xFB4F)]
ARABIC = [(0x0600, 0x06FF), (0x0750, 0x077F), (0x08A0, 0x08FF), (0xFB50, 0xFDFF), (0xFE70, 0xFEFF)]
# Joining Arabic glyphs scale to the full cell so their joins keep touching
# its edges; other glyphs keep their proportions and are centered.
JOINING_FORMS = [(0xFB50, 0xFDFF), (0xFE70, 0xFEFF)]
# Persian and Arabic share the basic alphabet; mixing their letterforms inside
# one word makes the design uneven. Keep the original tatweel as the common
# baseline reference for both this alphabet and the extended DejaVu letters.
VAZIR_CHARACTERS = (
    set(range(0x0621, 0x063B)) | set(range(0x0641, 0x064B))
    | set(map(ord, "پچژکگیۀ،؛؟٪٫٬"))
    | set(range(0x0660, 0x066A)) | set(range(0x06F0, 0x06FA))
)
# Vazir uses its nominal heh with yeh above for the isolated form.
VAZIR_ALIASES = {0xFBA4: 0x06C0}

STYLES = {
    "Regular": ("DejaVuSansMono.ttf", "DejaVuSans.ttf", 400),
    "Bold": ("DejaVuSansMono-Bold.ttf", "DejaVuSans-Bold.ttf", 700),
}

# Sizes of the symbols in em. The terminal cell is 0.6 em wide (JetBrains Mono)
# and its row spans at least -0.23 to 0.93 em around the baseline, as in
# Cascadia Mono.
GRID = 0.6
CENTER = 0.35
# A symbol of several cells continues past the edges of its cells, because
# terminals round the cell to whole pixels.
OVERLAP = 0.04

# The logos. Code point = LOGO_BASE + place in LOGOS * 2 + cell. Add a logo at
# the end: the places are the ones in tui/fileicons/agent_logo.go. The drawings
# are from Lobe Icons (MIT) and the registry of the Agent Client Protocol; the
# marks belong to their owners.
LOGO_BASE = 0x10D000
LOGO_DIR = ROOT / "scripts" / "agent_logos"
LOGOS = (
    "claude", "openai", "codex", "gemini", "antigravity", "kimi", "opencode", "cursor",
    "githubcopilot", "goose", "amp", "qwen", "cline", "junie", "kilocode", "kiro",
    "devin", "mistral", "auggie", "factory-droid", "openrouter", "anthropic", "deepseek",
    "ollama", "xai", "minimax", "groq", "zai", "alibaba", "crude", "crude-half", "chat",
)
LOGO_SIZE = 0.98  # the longest side in em, a little less than its two cells
# The icons of Nerd Fonts start at the edge of their cell and reach over the next
# one. A logo has its middle where they have theirs, so both stand on one axis.
LOGO_CENTER = 0.462

# The logos with an arrow. Code point = AWAY_BASE + place in LOGOS * 2 + cell. The
# logo is smaller and keeps its lower left corner, and the arrow stands in the
# upper right one with a clear space around it.
AWAY_BASE = 0x10D100
AWAY_SCALE = 0.84
AWAY_ARROW, AWAY_STROKE, AWAY_CLEAR = 0.33, 0.095, 0.075

# The scrollbars. Code point = BAR_BASE + direction * 8 + weight * 4 + part:
# direction 0 is vertical and 1 horizontal, weight 1 is under the pointer, and
# the parts are the start, the middle and the end of a thumb and a thumb of one
# cell. The horizontal track follows them, then the two cells of a meter: a line
# below a logo, as wide as the logo. The last three are the gap between two
# panels above each other: its start and its end, which round the corners of both
# panels, and the middle between them. Keep this layout identical to
# tui/fileicons/controls.go.
BAR_BASE = 0x10E000
BAR_WEIGHTS = (0.18, 0.30)
BAR_TRACK = 0.05
BAR_END = 0.05  # the space between a round end and the edge of its cell
# Half the length of the middle of a vertical thumb: a row of JetBrains Mono and
# a little more. A longer overlap shows as a darker spot at every joint.
BAR_REACH = 0.68
METER_Y, METER_WIDTH, METER_HALF = 0.84, 0.10, 0.44
# Half the height of the gap, and the round corners of the panels.
GAP_HALF, GAP_CORNER = 0.2, 0.42

# The corners of a filled row. Code point = CORNER_BASE + side * 3 + part: side 0
# is the left end of the fill and 1 the right one, and the parts are both corners,
# the top one and the bottom one. A glyph has the color around the fill and cuts a
# small round corner out of it. The edges are those of a row of JetBrains Mono.
CORNER_BASE = BAR_BASE + 22
CORNER = 0.25
ROW_TOP, ROW_BOTTOM = 1.02, -0.30


def within(code, ranges):
    return any(lo <= code <= hi for lo, hi in ranges)


def read_source(path, url, sha256):
    if path:
        data = Path(path).read_bytes()
    else:
        with urllib.request.urlopen(url, timeout=120) as response:
            data = response.read()
    digest = hashlib.sha256(data).hexdigest()
    if digest != sha256:
        sys.exit(f"{url}: archive sha256 {digest} does not match the pinned {sha256}")
    return zipfile.ZipFile(io.BytesIO(data))


def load(archive, path):
    return TTFont(io.BytesIO(archive.read(path)), recalcTimestamp=False)


def character_map(font):
    cmap = font.getBestCmap()
    if cmap is None:
        raise ValueError("source font has no Unicode character map")
    return cmap


def fitted_glyph(source, name, cell, joining):
    """Glyph `name` of `source`, decomposed and fitted to a cell `cell` wide."""
    glyphs = source.getGlyphSet()
    advance = source["hmtx"][name][0]
    recording = DecomposingRecordingPen(glyphs)
    glyphs[name].draw(recording)
    if advance == 0:
        # A combining mark keeps its position relative to the base it follows.
        scale, offset = 1.0, 0.0
    elif joining:
        scale, offset = cell / advance, 0.0
    else:
        scale = min(1.0, cell / advance)
        offset = (cell - advance * scale) / 2
    pen = TTGlyphPen(None)
    recording.replay(TransformPen(pen, (scale, 0, 0, 1, offset, 0)))
    return pen.glyph(), (cell if advance else 0)


def vazir_forms():
    """Map each selected letter to the presentation forms emitted by Crude."""
    forms = dict.fromkeys(VAZIR_CHARACTERS, "")
    for lo, hi in JOINING_FORMS:
        for code in range(lo, hi + 1):
            tag, _, base = unicodedata.decomposition(chr(code)).partition(" ")
            if base and " " not in base and int(base, 16) in VAZIR_CHARACTERS:
                forms[code] = tag
    return forms


def stroke_outline(recording, strength):
    """Expand ink in all directions without filling counters or adding advance."""
    outline = pathops.Path()
    recording.replay(outline.getPen())
    stroke = pathops.Path(outline)
    stroke.stroke(strength, pathops.LineCap.ROUND_CAP, pathops.LineJoin.ROUND_JOIN, 4)
    stroke.convertConicsToQuads(0.25)
    return pathops.op(outline, stroke, pathops.PathOp.UNION, clockwise=True)


def vazir_glyph(glyphs, name, cell, form, join_height, ascent, descent):
    """Keep outlines in the grid while aligning joining strokes to DejaVu."""
    recording = DecomposingRecordingPen(glyphs)
    glyphs[name].draw(recording)
    # Vazir Code Hack has the same em and width as DejaVu. Its tatweel's
    # 193-unit stroke is the design reference for horizontal joining strokes.
    # Match DejaVu's 184-unit regular stroke before expanding the bold outline.
    regular_join = 184
    strength = join_height - regular_join
    normalized = TTGlyphPen(None)
    recording.replay(TransformPen(normalized, (1, 0, 0, regular_join / 193, 0, 0)))
    outline = normalized.glyph()
    if strength:
        recording = DecomposingRecordingPen({})
        outline.draw(recording, None)
        pen = TTGlyphPen(None)
        drawing = stroke_outline(recording, strength)
        drawing.draw(TransformPen(pen, (1, 0, 0, 1, 0, strength / 2)))
        outline = pen.glyph()

    # Fit the actual outer stroke, not the source advance. Some Vazir finals
    # reach the nominal edge before their connector flattens to the baseline.
    # Put the flat stroke over the edge so it overlaps the next cell even at
    # small sizes. Unjoined ends keep a bearing and do not hide a half-space.
    points = getattr(outline, "coordinates")
    left, bottom, right, top = points.calcIntBounds()
    joins_left = form in ("<initial>", "<medial>")
    joins_right = form in ("<final>", "<medial>")
    at_left = -32 if joins_left else max(24, left)
    at_right = cell + 32 if joins_right else min(cell - 24, right)
    stretch = (at_right - at_left) / (right - left)
    # Fit deep bowls and tall marks within the row, without moving the join.
    below_baseline = min(1, (descent + 16) / min(-1, bottom))
    above_join = min(1, (ascent - 24 - join_height) / max(1, top - join_height))
    for i, (x, y) in enumerate(points):
        if y < 0:
            y *= below_baseline
        elif y > join_height:
            y = join_height + (y - join_height) * above_join
        points[i] = (at_left + (x - left) * stretch, y)
    points.toInt()
    return outline


def set_glyph(font, code, name, glyph, advance):
    font["glyf"][name] = glyph
    glyph.recalcBounds(font["glyf"])
    font["hmtx"][name] = (advance, getattr(glyph, "xMin", 0))
    for table in font["cmap"].tables:
        if table.isUnicode():
            table.cmap[code] = name


def preserve_components(font, replacements):
    """Keep the original shapes used inside unreplaced DejaVu composites."""
    glyf = font["glyf"]
    order = list(font.getGlyphOrder())
    saved = {}

    def preserve(name):
        if name not in replacements:
            return name
        if name not in saved:
            target = name + ".dejavu"
            saved[name] = target
            original = deepcopy(glyf[name])
            if original.isComposite():
                for component in original.components:
                    component.glyphName = preserve(component.glyphName)
            glyf[target] = original
            font["hmtx"][target] = font["hmtx"][name]
            order.append(target)
        return saved[name]

    for name in list(order):
        if name not in replacements and glyf[name].isComposite():
            for component in glyf[name].components:
                component.glyphName = preserve(component.glyphName)
    font.setGlyphOrder(order)


def stroked(path, width, cap):
    result = pathops.Path(path)
    result.stroke(width, cap, pathops.LineJoin.ROUND_JOIN, 4)
    result.convertConicsToQuads(0.25)
    return result


def add_symbols(font, cell, symbols):
    """Add the outlines of symbols, {code: (name, outline)}, one cell wide each."""
    order, names = list(font.getGlyphOrder()), {}
    for code, (name, outline) in symbols.items():
        pen = TTGlyphPen(None)
        outline.convertConicsToQuads(0.25)
        outline.draw(Cu2QuPen(pen, max_err=1.0))
        glyph = pen.glyph()
        font["glyf"][name] = glyph
        glyph.recalcBounds(font["glyf"])
        font["hmtx"][name] = (cell, getattr(glyph, "xMin", 0))
        order.append(name)
        names[code] = name
    font.setGlyphOrder(order)
    # BMP subtables cannot hold these code points. Windows reads (3, 10).
    cmap = font["cmap"]
    if not any(t.platformID == 3 and t.platEncID == 10 for t in cmap.tables):
        full = next(t for t in cmap.tables if t.format == 12)
        table = CmapSubtable.newSubtable(12)
        table.platformID, table.platEncID, table.language = 3, 10, 0
        table.cmap = dict(full.cmap)
        cmap.tables.append(table)
    for table in cmap.tables:
        if table.format == 12:
            table.cmap.update(names)
    os2 = font["OS/2"]
    setattr(os2, "ulUnicodeRange3", getattr(os2, "ulUnicodeRange3") | 1 << (90 - 64))  # plane 15-16 private use


def bar(em, horizontal, width, start, end):
    """A line along the middle of a cell. A true end is round and in the cell."""
    middle, half = (CENTER, GRID / 2) if horizontal else (GRID / 2, 0.58)
    center = GRID / 2 if horizontal else CENTER
    reach = GRID / 2 + OVERLAP if horizontal else BAR_REACH
    low = center - (half - BAR_END if start else reach)
    high = center + (half - BAR_END if end else reach)
    cap = pathops.LineCap.ROUND_CAP
    low, high = low + (width / 2 if start else 0), high - (width / 2 if end else 0)
    path = pathops.Path()
    if horizontal:
        path.moveTo(low * em, middle * em)
        path.lineTo(high * em, middle * em)
    else:
        path.moveTo(middle * em, low * em)
        path.lineTo(middle * em, high * em)
    return stroked(path, width * em, cap)


def scrollbars(em):
    """The outlines of the scrollbars by code point."""
    symbols = {}
    for horizontal in (0, 1):
        for weight, width in enumerate(BAR_WEIGHTS):
            for part, (start, end) in enumerate(((1, 0), (0, 0), (0, 1), (1, 1))):
                # The start of a vertical thumb is its top, where y is high.
                ends = (start, end) if horizontal else (end, start)
                name = f"bar.{'across' if horizontal else 'down'}.{weight}.{part}"
                symbols[BAR_BASE + horizontal * 8 + weight * 4 + part] = name, bar(em, horizontal, width, *ends)
    symbols[BAR_BASE + 16] = "bar.track", bar(em, 1, BAR_TRACK, 0, 0)
    ends = LOGO_CENTER - METER_HALF + METER_WIDTH / 2, LOGO_CENTER + METER_HALF - METER_WIDTH / 2
    for half, (low, high) in enumerate(((ends[0], GRID + OVERLAP), (-OVERLAP, ends[1] - GRID))):
        path = pathops.Path()
        path.moveTo(low * em, METER_Y * em)
        path.lineTo(high * em, METER_Y * em)
        symbols[BAR_BASE + 17 + half] = f"meter.{half}", stroked(path, METER_WIDTH * em, pathops.LineCap.ROUND_CAP)
    symbols[BAR_BASE + 19] = "gap.start", panel_gap(em, 1, 0)
    symbols[BAR_BASE + 20] = "gap.middle", panel_gap(em, 0, 0)
    symbols[BAR_BASE + 21] = "gap.end", panel_gap(em, 0, 1)
    return symbols


def corners(em):
    """What the round corners of a filled row leave out, by code point."""
    symbols, bend = {}, 0.5523 * CORNER
    for side in range(2):
        edge, inward = side * GRID, 1 - 2 * side
        for part, name in enumerate(("both", "top", "bottom")):
            path = pathops.Path()
            for row, away in ((ROW_TOP, 1), (ROW_BOTTOM, -1)):
                if name == ("top" if away < 0 else "bottom"):
                    continue
                points = [
                    (edge - inward * OVERLAP / 2, row + away * OVERLAP),
                    (edge + inward * CORNER, row + away * OVERLAP),
                    (edge + inward * CORNER, row),
                ]
                path.moveTo(*[value * em for value in points[0]])
                for point in points[1:]:
                    path.lineTo(*[value * em for value in point])
                path.cubicTo(*[value * em for value in (
                    edge + inward * (CORNER - bend), row, edge, row - away * (CORNER - bend), edge, row - away * CORNER)])
                path.lineTo((edge - inward * OVERLAP / 2) * em, (row - away * CORNER) * em)
                path.close()
            path.simplify(clockwise=True)
            symbols[CORNER_BASE + side * 3 + part] = f"corner.{'left' if side == 0 else 'right'}.{name}", path
    return symbols


def panel_gap(em, start, end):
    """The gap between two panels in one cell. At a round side it widens around
    the corner of the panel above and of the one below."""
    top, bottom, bend = CENTER + GAP_HALF, CENTER - GAP_HALF, 0.5523 * GAP_CORNER
    left, right = -OVERLAP / 2, GRID + OVERLAP / 2
    path = pathops.Path()

    def to(x, y, *curve):
        points = [value * em for value in (*curve, x, y)]
        path.cubicTo(*points) if curve else path.lineTo(*points)

    if start:
        path.moveTo(left * em, (top + GAP_CORNER) * em)
        to(0, top + GAP_CORNER)
        to(GAP_CORNER, top, 0, top + GAP_CORNER - bend, GAP_CORNER - bend, top)
    else:
        path.moveTo(left * em, top * em)
    if end:
        to(GRID - GAP_CORNER, top)
        to(GRID, top + GAP_CORNER, GRID - GAP_CORNER + bend, top, GRID, top + GAP_CORNER - bend)
        to(right, top + GAP_CORNER)
        to(right, bottom - GAP_CORNER)
        to(GRID, bottom - GAP_CORNER)
        to(GRID - GAP_CORNER, bottom, GRID, bottom - GAP_CORNER + bend, GRID - GAP_CORNER + bend, bottom)
    else:
        to(right, top)
        to(right, bottom)
    if start:
        to(GAP_CORNER, bottom)
        to(0, bottom - GAP_CORNER, GAP_CORNER - bend, bottom, 0, bottom - GAP_CORNER + bend)
        to(left, bottom - GAP_CORNER)
    else:
        to(left, bottom)
    path.close()
    return path


def logo_outline(name, em):
    """The drawing of a logo on the axis of the icons and the middle of a row."""
    outline = pathops.Path()
    SVGPath(str(LOGO_DIR / f"{name}.svg")).draw(outline.getPen())
    outline.fillType = pathops.FillType.EVEN_ODD
    outline.simplify()
    left, top, right, bottom = outline.bounds
    scale = LOGO_SIZE * em / max(right - left, bottom - top)
    placed = pathops.Path()
    outline.draw(TransformPen(placed.getPen(), (
        scale, 0, 0, -scale,
        LOGO_CENTER * em - scale * (left + right) / 2,
        CENTER * em + scale * (top + bottom) / 2,
    )))
    return placed


def away_outline(logo, em):
    """A logo with a tilted arrow in its upper right corner."""
    left, right = (LOGO_CENTER - LOGO_SIZE / 2) * em, (LOGO_CENTER + LOGO_SIZE / 2) * em
    bottom, top = (CENTER - LOGO_SIZE / 2) * em, (CENTER + LOGO_SIZE / 2) * em
    small = pathops.Path()
    logo.draw(TransformPen(small.getPen(), (
        AWAY_SCALE, 0, 0, AWAY_SCALE, left * (1 - AWAY_SCALE), bottom * (1 - AWAY_SCALE))))
    edge, size = AWAY_STROKE * em / 2, AWAY_ARROW * em
    tip, low = (right - edge, top - edge), (right - edge - size, top - edge - size)
    arrow = pathops.Path()
    arrow.moveTo(*low)
    arrow.lineTo(*tip)
    arrow.moveTo(tip[0] - size * 0.82, tip[1])
    arrow.lineTo(*tip)
    arrow.lineTo(tip[0], tip[1] - size * 0.82)
    space = stroked(arrow, (AWAY_STROKE + 2 * AWAY_CLEAR) * em, pathops.LineCap.ROUND_CAP)
    line = stroked(arrow, AWAY_STROKE * em, pathops.LineCap.ROUND_CAP)
    rest = pathops.op(small, space, pathops.PathOp.DIFFERENCE, clockwise=True)
    return pathops.op(rest, line, pathops.PathOp.UNION, clockwise=True)


def logos(em):
    """The two halves of every logo by code point."""
    grid, overlap = GRID * em, OVERLAP * em
    symbols = {}
    drawings = [(LOGO_BASE, "logo", place, logo, logo_outline(logo, em)) for place, logo in enumerate(LOGOS)]
    drawings += [(AWAY_BASE, "away", place, logo, away_outline(outline, em)) for _, _, place, logo, outline in drawings]
    for base, kind, place, logo, outline in drawings:
        for half in range(2):
            clip = pathops.Path()
            left, right = half * grid - overlap, (half + 1) * grid + overlap
            clip.moveTo(left, -em)
            clip.lineTo(right, -em)
            clip.lineTo(right, 2 * em)
            clip.lineTo(left, 2 * em)
            clip.close()
            shape = pathops.op(outline, clip, pathops.PathOp.INTERSECTION, clockwise=True)
            placed = pathops.Path()
            shape.draw(TransformPen(placed.getPen(), (1, 0, 0, 1, -half * grid, 0)))
            symbols[base + place * 2 + half] = f"{kind}.{logo}.{half}", placed
    return symbols


def build(archive, vazir, style):
    mono_name, sans_name, weight = STYLES[style]
    mono = load(archive, SOURCE_DIR + "ttf/" + mono_name)
    sans = load(archive, SOURCE_DIR + "ttf/" + sans_name)
    mono_cmap = character_map(mono)
    cell = mono["hmtx"][mono_cmap[ord("M")]][0]

    keep = sorted(c for c in mono_cmap if within(c, ARABIC))
    options = subset.Options()
    options.layout_features = ["mark", "mkmk"]  # positioning only
    options.drop_tables += ["GSUB", "kern"]
    options.parse_opts(["--name-IDs=*", "--name-languages=*"])
    options.glyph_names = True
    options.notdef_outline = True
    options.recalc_timestamp = False
    subsetter = subset.Subsetter(options)
    subsetter.populate(unicodes=keep)
    subsetter.subset(mono)

    cmap = character_map(mono)
    added = []
    for code, name in sorted(character_map(sans).items()):
        if code in cmap or not (within(code, HEBREW) or within(code, ARABIC)):
            continue
        glyph, advance = fitted_glyph(sans, name, cell, within(code, JOINING_FORMS))
        target = name if name not in mono["glyf"].glyphs else name + ".sans"
        set_glyph(mono, code, target, glyph, advance)
        added.append(target)
    order = mono.getGlyphOrder()
    mono.setGlyphOrder(order + [g for g in added if g not in order])

    # Preserve glyph names for existing mark anchors. Isolate old components
    # first so changing a letter does not redraw an extended Arabic glyph.
    vazir_cmap = character_map(vazir)
    vazir_glyphs = vazir.getGlyphSet()
    tatweel = mono["glyf"][cmap[0x0640]]
    forms = vazir_forms()
    preserve_components(mono, {cmap[code] for code in forms.keys() & cmap.keys()})
    order = list(mono.getGlyphOrder())
    for code, form in sorted(forms.items()):
        source = vazir_cmap[VAZIR_ALIASES.get(code, code)]
        target = cmap.get(code, f"uni{code:04X}")
        if code not in cmap:
            order.append(target)
        glyph = vazir_glyph(vazir_glyphs, source, cell, form, tatweel.yMax,
                            mono["hhea"].ascent, mono["hhea"].descent)
        set_glyph(mono, code, target, glyph, cell)
    mono.setGlyphOrder(order)
    em = getattr(mono["head"], "unitsPerEm")
    symbols = logos(em) | scrollbars(em) | corners(em)
    add_symbols(mono, cell, symbols)

    names = mono["name"]
    for name_id in (16, 17, 21, 22):
        names.removeNames(nameID=name_id)
    for name_id, value in {
        1: FAMILY,
        2: style,
        3: f"{FAMILY} {style}; {VERSION}",
        4: FAMILY if style == "Regular" else f"{FAMILY} {style}",
        5: VERSION,
        6: f"CrudeRTL-{style}",
    }.items():
        names.setName(value, name_id, 3, 1, 0x409)
        names.setName(value, name_id, 1, 0, 0)
    # fontTools loads these OpenType fields dynamically from table schemas.
    setattr(mono["head"], "fontRevision", REVISION)
    os2 = mono["OS/2"]
    setattr(os2, "usWeightClass", weight)
    setattr(mono["post"], "isFixedPitch", 1)
    setattr(getattr(os2, "panose"), "bProportion", 9)  # monospaced
    return mono, len(forms), len(symbols)


def main():
    parser = argparse.ArgumentParser(description=DESCRIPTION)
    parser.add_argument("--source", help="local copy of the pinned DejaVu 2.37 TTF archive")
    parser.add_argument("--vazir-source", help="local copy of the pinned Vazir Code 1.1.2 source archive")
    args = parser.parse_args()
    with (
        read_source(args.source, SOURCE_URL, SOURCE_SHA256) as archive,
        read_source(args.vazir_source, VAZIR_URL, VAZIR_SHA256) as vazir_archive,
    ):
        vazir = load(vazir_archive, VAZIR_DIR + VAZIR_FACE)
        OUT.mkdir(parents=True, exist_ok=True)
        for style in STYLES:
            font, fitted, symbols = build(archive, vazir, style)
            if "GSUB" in font:
                sys.exit("glyph substitution survived the build")
            path = OUT / f"CrudeRTL-{style}.ttf"
            font.save(path)
            print(f"{path.relative_to(ROOT)}: {fitted} Arabic and Persian glyphs fitted from Vazir Code, {symbols} symbols")
        (OUT / "LICENSE-DejaVu").write_bytes(archive.read(SOURCE_DIR + "LICENSE"))
        (OUT / "LICENSE-Vazir-Code").write_bytes(vazir_archive.read(VAZIR_DIR + "LICENSE"))


if __name__ == "__main__":
    main()
