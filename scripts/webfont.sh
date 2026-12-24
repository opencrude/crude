#!/usr/bin/env bash
# Builds the browser client's terminal font, app/internal/webpage/static/
# crude-mono-{regular,bold}.woff2: JetBrains Mono Nerd Font cut down to the
# text, symbols and Nerd Font icons that Crude draws. Run it again when
# Crude or go-devicons starts to use another icon.
#
#   scripts/webfont.sh JetBrainsMonoNerdFont-Regular.ttf JetBrainsMonoNerdFont-Bold.ttf
#
# The fonts come from https://github.com/ryanoasis/nerd-fonts (version 3)
# under the SIL Open Font License; see assets/fonts/LICENSE-JetBrains-Mono.
# Needs uv (https://docs.astral.sh/uv/) for fontTools.
set -euo pipefail

if [ "$#" -ne 2 ]; then
	echo "usage: $0 REGULAR.ttf BOLD.ttf" >&2
	exit 2
fi
root=$(cd "$(dirname "$0")/.." && pwd)
devicons=$(cd "$root" && go list -m -f '{{.Dir}}' github.com/epilande/go-devicons)
out="$root/app/internal/webpage/static"

uv run --quiet --no-project --with 'fonttools[woff]==4.63.0' python3 - "$root" "$devicons" "$out" "$1" "$2" <<'PY'
import os
import re
import sys

from fontTools import subset
from fontTools.ttLib import TTFont

root, devicons, out, regular, bold = sys.argv[1:]

def private(code):
    # U+10F000-U+10F2FF are shapes the browser terminal draws itself
    # (ghostty-web drawShape), not font glyphs.
    return (0xE000 <= code <= 0xF8FF or code >= 0xF0000) and not 0x10F000 <= code <= 0x10F2FF

# Every Nerd Font icon in Crude's sources and in the file-type catalogue.
icons = set()
escape = re.compile(r'\\u([0-9a-fA-F]{4})|\\U([0-9a-fA-F]{8})')
for top in (root, devicons):
    for folder, dirs, files in os.walk(top):
        dirs[:] = [d for d in dirs if d not in ('.git', 'third_party', 'node_modules', 'site', 'dist', '.claude')]
        for name in files:
            if not name.endswith('.go') or name.endswith('_test.go'):
                continue
            with open(os.path.join(folder, name), encoding='utf-8', errors='replace') as f:
                text = f.read()
            icons.update(ord(c) for c in text if private(ord(c)))
            for short, long in escape.findall(text):
                code = int(short or long, 16)
                if private(code):
                    icons.add(code)

# Text and the symbol blocks a terminal shell draws: Latin, Greek and
# Cyrillic letters, punctuation, arrows, math, box drawing, blocks, shapes,
# Braille spinners and the Powerline separators.
ranges = [
    (0x20, 0x7E), (0xA0, 0x24F), (0x370, 0x3FF), (0x400, 0x4FF),
    (0x2000, 0x206F), (0x20A0, 0x20CF), (0x2100, 0x214F), (0x2190, 0x23FF),
    (0x2400, 0x243F), (0x2460, 0x24FF), (0x2500, 0x27BF), (0x27C0, 0x28FF),
    (0x2900, 0x297F), (0x2B00, 0x2BFF), (0xE0A0, 0xE0D7), (0xFFFD, 0xFFFD),
]
codes = {c for lo, hi in ranges for c in range(lo, hi + 1)} | icons

# Characters that show as color emoji by default stay with the emoji font.
emoji = [
    (0x231A, 0x231B), (0x23E9, 0x23EC), (0x23F0, 0x23F0), (0x23F3, 0x23F3),
    (0x25FD, 0x25FE), (0x2614, 0x2615), (0x2648, 0x2653), (0x267F, 0x267F),
    (0x2693, 0x2693), (0x26A1, 0x26A1), (0x26AA, 0x26AB), (0x26BD, 0x26BE),
    (0x26C4, 0x26C5), (0x26CE, 0x26CE), (0x26D4, 0x26D4), (0x26EA, 0x26EA),
    (0x26F2, 0x26F3), (0x26F5, 0x26F5), (0x26FA, 0x26FA), (0x26FD, 0x26FD),
    (0x2705, 0x2705), (0x270A, 0x270B), (0x2728, 0x2728), (0x274C, 0x274C),
    (0x274E, 0x274E), (0x2753, 0x2755), (0x2757, 0x2757), (0x2795, 0x2797),
    (0x27B0, 0x27B0), (0x27BF, 0x27BF), (0x2B1B, 0x2B1C), (0x2B50, 0x2B50),
    (0x2B55, 0x2B55),
]
codes -= {c for lo, hi in emoji for c in range(lo, hi + 1)}

for source, name in ((regular, 'crude-mono-regular.woff2'), (bold, 'crude-mono-bold.woff2')):
    font = TTFont(source)
    have = set(font.getBestCmap())
    missing = sorted(c for c in icons if c not in have)
    if missing:
        sys.exit('%s lacks icons Crude uses: %s' % (source, ' '.join('U+%04X' % c for c in missing[:20])))
    options = subset.Options()
    options.flavor = 'woff2'
    options.layout_features = ['*']
    options.name_IDs = ['*']
    options.name_languages = ['*']
    options.notdef_outline = True
    options.recalc_bounds = True
    sub = subset.Subsetter(options)
    sub.populate(unicodes=sorted(codes & have))
    sub.subset(font)
    path = os.path.join(out, name)
    font.flavor = 'woff2'
    font.save(path)
    print('%s: %d characters, %d icons, %d bytes' % (name, len(codes & have), len(icons), os.path.getsize(path)))
PY
