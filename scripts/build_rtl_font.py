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

Crude RTL also carries Crude's own symbols in private-use code points: the
Errand usage ring, a circle around a four-pointed star that shows each whole
percent. A terminal draws one glyph per cell, so each state is three glyphs
(left, middle, right) that join at the cell edges. Crude paints them only
when it knows that the terminal uses this font (tui/fileicons).

The logos of the agents and services that a person can sign in to are there
too, from the drawings in scripts/agent_logos. Each one is two cells wide.

Usage:
    uv run scripts/build_rtl_font.py [--source dejavu.zip] [--vazir-source vazir.zip]

When a local archive is not given, downloads and checks the pinned source.
Writes the two Crude RTL faces and their upstream licenses to assets/fonts.
"""

import argparse
import hashlib
import io
import math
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
REVISION = 6.00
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

# The Errand usage ring. Code point = RING_BASE + (star * 3 + cell) * RING_STRIDE
# + percent: star 0 is solid and 1 is the outline shown while Errand works;
# cell 0 is left of the star, 1 holds the star, 2 is right of it. Keep this
# layout identical to tui/ui/progress_ring.go.
RING_BASE = 0x10C000
RING_STRIDE = 128
RING_PERCENTS = range(101)
# Sizes in em. The terminal cell is 0.6 em wide (JetBrains Mono) and its row
# spans at least -0.23 to 0.93 em around the baseline, as in Cascadia Mono;
# the ring stays inside DejaVu's ascent and descent. The track is a hairline
# and the remaining usage a heavy arc, so one ink color still reads as a meter.
RING_GRID = 0.6
RING_CENTER = 0.35
RING_OUTER = 0.576
RING_ARC = 0.10
RING_TRACK = 0.038
RING_STAR = 0.40
RING_STAR_OUTLINE = 0.06
# Strokes continue past the cell edges, because terminals round the cell
# width to whole pixels.
RING_OVERLAP = 0.04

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
    "ollama", "xai", "minimax", "groq", "zai", "alibaba",
)
LOGO_SIZE = 0.98  # the longest side in em, a little less than its two cells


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


def ring_arc(cx, cy, radius, end):
    """A clockwise arc from 12 o'clock to `end` degrees, as cubic curves."""
    path = pathops.Path()

    def point(degrees):
        theta = math.radians(degrees)
        return cx + radius * math.sin(theta), cy + radius * math.cos(theta)

    steps = max(1, math.ceil(end / 30))
    path.moveTo(*point(0))
    for i in range(steps):
        a, b = end * i / steps, end * (i + 1) / steps
        k = 4 / 3 * math.tan(math.radians(b - a) / 4) * radius
        (ax, ay), (bx, by) = point(a), point(b)
        ta, tb = math.radians(a), math.radians(b)
        path.cubicTo(ax + k * math.cos(ta), ay - k * math.sin(ta),
                     bx - k * math.cos(tb), by + k * math.sin(tb), bx, by)
    if end >= 360:
        path.close()
    return path


def stroked(path, width, cap):
    result = pathops.Path(path)
    result.stroke(width, cap, pathops.LineJoin.ROUND_JOIN, 4)
    result.convertConicsToQuads(0.25)
    return result


def four_pointed_star(cx, cy, radius):
    """Four broad, curved wings with the same reach along both axes."""
    path = pathops.Path()
    path.moveTo(cx, cy + radius)
    bend = radius * 0.22
    for (x, y), (u, v) in (((0, 1), (1, 0)), ((1, 0), (0, -1)),
                           ((0, -1), (-1, 0)), ((-1, 0), (0, 1))):
        path.quadTo(cx + (x + u) * bend, cy + (y + v) * bend,
                    cx + u * radius, cy + v * radius)
    path.close()
    return path


def ring_cell_glyph(em, cell, percent, outline):
    """One cell of the ring at `percent`, with its part of the star."""
    grid, overlap = RING_GRID * em, RING_OVERLAP * em
    cx, cy = (1.5 - cell) * grid, RING_CENTER * em
    radius = (RING_OUTER - RING_ARC / 2) * em
    track = ring_arc(cx, cy, radius, 360)
    shape = stroked(track, RING_TRACK * em, pathops.LineCap.BUTT_CAP)
    if percent:
        arc = ring_arc(cx, cy, radius, 360 * percent / 100)
        cap = pathops.LineCap.BUTT_CAP if percent == 100 else pathops.LineCap.ROUND_CAP
        shape = pathops.op(shape, stroked(arc, RING_ARC * em, cap), pathops.PathOp.UNION)
    if outline:
        width = RING_STAR_OUTLINE * em
        star = stroked(four_pointed_star(cx, cy, RING_STAR * em - width / 2), width, pathops.LineCap.ROUND_CAP)
    else:
        star = four_pointed_star(cx, cy, RING_STAR * em)
    shape = pathops.op(shape, star, pathops.PathOp.UNION)
    clip = pathops.Path()
    clip.moveTo(-overlap, -em)
    clip.lineTo(grid + overlap, -em)
    clip.lineTo(grid + overlap, 2 * em)
    clip.lineTo(-overlap, 2 * em)
    clip.close()
    shape = pathops.op(shape, clip, pathops.PathOp.INTERSECTION, clockwise=True)
    shape.convertConicsToQuads(0.25)
    pen = TTGlyphPen(None)
    shape.draw(Cu2QuPen(pen, max_err=1.0))
    return pen.glyph()


def ring_cell_states(em, cell):
    """Map each percent to the percent whose glyph this cell shares.

    A cell changes only while the end of the arc is inside it. Every percent
    in a run whose arc ends outside the cell draws the same part of the ring.
    """
    grid, overlap = RING_GRID * em, RING_OVERLAP * em
    left, right = (cell - 1.5) * grid - overlap, (cell - 0.5) * grid + overlap
    radius = (RING_OUTER - RING_ARC / 2) * em
    reach = RING_ARC * em / 2 + 8  # the arc's round end, plus a margin

    def inside(percent):
        x = radius * math.sin(math.radians(360 * percent / 100))
        return left - reach <= x <= right + reach

    states, run = {}, None
    for percent in RING_PERCENTS:
        if inside(percent):
            states[percent], run = percent, None
        else:
            run = percent if run is None else run
            states[percent] = run
    return states


def add_progress_rings(font, cell):
    """Add the Errand usage ring glyphs and map them in the Unicode tables."""
    em = getattr(font["head"], "unitsPerEm")
    order = list(font.getGlyphOrder())
    names = {}
    for star, prefix in ((0, "solid"), (1, "outline")):
        for position, side in enumerate(("left", "star", "right")):
            states = ring_cell_states(em, position)
            for percent in RING_PERCENTS:
                shared = states[percent]
                name = f"ring.{prefix}.{side}.{shared:03d}"
                if name not in font["glyf"].glyphs:
                    glyph = ring_cell_glyph(em, position, shared, star == 1)
                    font["glyf"][name] = glyph
                    glyph.recalcBounds(font["glyf"])
                    font["hmtx"][name] = (cell, getattr(glyph, "xMin", 0))
                    order.append(name)
                names[RING_BASE + (star * 3 + position) * RING_STRIDE + percent] = name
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
    return len(set(names.values()))


def logo_outline(name, em):
    """The drawing of a logo, centered on two cells and on the middle of a row."""
    outline = pathops.Path()
    SVGPath(str(LOGO_DIR / f"{name}.svg")).draw(outline.getPen())
    outline.fillType = pathops.FillType.EVEN_ODD
    outline.simplify()
    left, top, right, bottom = outline.bounds
    scale = LOGO_SIZE * em / max(right - left, bottom - top)
    placed = pathops.Path()
    outline.draw(TransformPen(placed.getPen(), (
        scale, 0, 0, -scale,
        RING_GRID * em - scale * (left + right) / 2,
        RING_CENTER * em + scale * (top + bottom) / 2,
    )))
    return placed


def add_logos(font, cell):
    """Add the two halves of every logo and map them in the Unicode tables."""
    em = getattr(font["head"], "unitsPerEm")
    grid, overlap = RING_GRID * em, RING_OVERLAP * em
    order = list(font.getGlyphOrder())
    names = {}
    for place, logo in enumerate(LOGOS):
        outline = logo_outline(logo, em)
        for half in range(2):
            clip = pathops.Path()
            left, right = half * grid - overlap, (half + 1) * grid + overlap
            clip.moveTo(left, -em)
            clip.lineTo(right, -em)
            clip.lineTo(right, 2 * em)
            clip.lineTo(left, 2 * em)
            clip.close()
            shape = pathops.op(outline, clip, pathops.PathOp.INTERSECTION, clockwise=True)
            shape.convertConicsToQuads(0.25)
            pen = TTGlyphPen(None)
            shape.draw(Cu2QuPen(TransformPen(pen, (1, 0, 0, 1, -half * grid, 0)), max_err=1.0))
            glyph, name = pen.glyph(), f"logo.{logo}.{half}"
            font["glyf"][name] = glyph
            glyph.recalcBounds(font["glyf"])
            font["hmtx"][name] = (cell, getattr(glyph, "xMin", 0))
            order.append(name)
            names[LOGO_BASE + place * 2 + half] = name
    font.setGlyphOrder(order)
    for table in font["cmap"].tables:
        if table.format == 12:
            table.cmap.update(names)
    return len(LOGOS)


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
    rings = add_progress_rings(mono, cell)
    logos = add_logos(mono, cell)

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
    return mono, len(forms), rings, logos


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
            font, fitted, rings, logos = build(archive, vazir, style)
            if "GSUB" in font:
                sys.exit("glyph substitution survived the build")
            path = OUT / f"CrudeRTL-{style}.ttf"
            font.save(path)
            print(f"{path.relative_to(ROOT)}: {fitted} Arabic and Persian glyphs fitted from Vazir Code, {rings} ring glyphs, {logos} logos")
        (OUT / "LICENSE-DejaVu").write_bytes(archive.read(SOURCE_DIR + "LICENSE"))
        (OUT / "LICENSE-Vazir-Code").write_bytes(vazir_archive.read(VAZIR_DIR + "LICENSE"))


if __name__ == "__main__":
    main()
