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
from fontTools.pens.recordingPen import DecomposingRecordingPen
from fontTools.pens.transformPen import TransformPen
from fontTools.pens.ttGlyphPen import TTGlyphPen
from fontTools.ttLib import TTFont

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
REVISION = 4.0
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
    return mono, len(forms)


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
            font, fitted = build(archive, vazir, style)
            if "GSUB" in font:
                sys.exit("glyph substitution survived the build")
            path = OUT / f"CrudeRTL-{style}.ttf"
            font.save(path)
            print(f"{path.relative_to(ROOT)}: {fitted} Arabic and Persian glyphs fitted from Vazir Code")
        (OUT / "LICENSE-DejaVu").write_bytes(archive.read(SOURCE_DIR + "LICENSE"))
        (OUT / "LICENSE-Vazir-Code").write_bytes(vazir_archive.read(VAZIR_DIR + "LICENSE"))


if __name__ == "__main__":
    main()
