#!/usr/bin/env bash
# Open the production binary and verify native Markdown selection and clipboard.
# Usage: scripts/test_markdown_copy.sh /path/to/crude /new/evidence-directory
set -euo pipefail
repo=$(cd "$(dirname "$0")/.." && pwd)
CRUDE_BIN=$(realpath "${1:?give the built crude binary}")
export CRUDE_BIN
test -x "$CRUDE_BIN"
output=$(realpath -m "${2:?give a new evidence directory}")
mkdir "$output"
work=$(mktemp -d "${CRUDE_TEMP_DIR:-/tmp}/markdown-copy-XXXXXX")
# Core sockets need a real short profile path. Never attach to the live profile.
CRUDE_HOME=$(mktemp -d /tmp/crude-copy-XXXXXX)
export CRUDE_HOME
cleanup() {
  "$CRUDE_BIN" --core-stop >/dev/null 2>&1 || true
  for pid in "${watcher:-}" "${wm:-}" "${display:-}"; do
    if [[ -n "$pid" ]]; then kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; fi
  done
  rm -rf -- "$work" "$CRUDE_HOME"
}
trap cleanup EXIT

export CRUDE_ARGS=guide.md TERMINAL=alacritty KEEP_OPEN=0
mkdir "$CRUDE_HOME/.crude"
printf '%s\n' '{"onboarding":{"introduction_completed":true,"ai_setup_reminder_hidden":true}}' > "$CRUDE_HOME/.crude/config.json"
python3 - "$work" <<'PY'
from pathlib import Path
import sys

work = Path(sys.argv[1])
long_arg = 'before-' + 'abcdef0123456789' * 15 + '-after'
command = f"printf '%s\\n' \\\n    '{long_arg}' \\\n    'DONE'"
code = "if True:\n\tvalue = '界é👩‍💻'\n\tassert value.endswith('👩‍💻')  \n\tprint(value)"
(work / 'guide.md').write_text('# Copy check\n\n```bash\n' + command
                             + '\n```\n\n```python\n' + code + '\n```\n\nText after the blocks.\n', encoding='utf-8')
(work / 'command.want').write_text(command, encoding='utf-8')
(work / 'code.want').write_text(code, encoding='utf-8')
(work / 'command.out').write_text(f'{long_arg}\nDONE\n', encoding='utf-8')
(work / 'code.out').write_text('界é👩‍💻\n', encoding='utf-8')
PY

# Isolate both pointer input and the actual OS clipboard from the user session.
unset WAYLAND_DISPLAY WAYLAND_SOCKET
Xvfb -displayfd 3 -screen 0 1800x1040x24 -nolisten tcp 3>"$work/display" >"$output/display.log" 2>&1 &
display=$!
for _ in {1..100}; do test ! -s "$work/display" || break; sleep .05; done
test -s "$work/display"
DISPLAY=:$(cat "$work/display")
export DISPLAY
openbox >"$output/window-manager.log" 2>&1 &
wm=$!
sleep .4

capture_copy() {
  local cols=$1 rows=$2 font=$3 shell_last=$4 code_first=$5 code_last=$6
  local dest="$output/${cols}x$rows"
  local phase
  # A separate workspace for each size shows the trust question exactly
  # once. Return must never insert a newline into the editable preview.
  export CRUDE_CWD="$work/${cols}x$rows"
  mkdir "$dest" "$CRUDE_CWD"
  cp "$work/guide.md" "$CRUDE_CWD/guide.md"
  export CRUDE_CAPTURE_EVIDENCE="$dest/ready"
  printf sentinel | xclip -selection clipboard -i >/dev/null 2>&1
  (
    for phase in release command copy_menu code; do
      # Read from X11 while the writer is alive, after the corresponding
      # screenshot. Signal the driver so it doesn't close the clipboard owner.
      for _ in {1..240}; do compgen -G "$dest/*-$phase.png" >/dev/null && break; sleep .05; done
      timeout 2 xclip -selection clipboard -o > "$dest/$phase.bytes"
      printf '%s\n' "$phase" >> "$CRUDE_CAPTURE_EVIDENCE"
    done
  ) & watcher=$!
  # The fixture overflows at both widths. These are zero-based painted cells,
  # not Markdown columns; drag backwards through the second block.
  COLS="$cols" ROWS="$rows" FONT_SIZE="$font" "$repo/scripts/tuishot.sh" "$dest" \
    key:Return "drag:15,8,24,$shell_last" shot:release await:release \
    key:ctrl+c shot:command await:command "drag:30,$code_last,15,$code_first" \
    "click:16,$code_first,3" shot:copy_menu await:copy_menu key:Return shot:code await:code \
    key:ctrl+q quit:ctrl+q
  wait "$watcher"
  watcher=
  printf sentinel | cmp - "$dest/release.bytes"
  cmp "$work/command.want" "$dest/command.bytes"
  cmp "$dest/command.bytes" "$dest/copy_menu.bytes"
  cmp "$work/code.want" "$dest/code.bytes"
  # Only execute after proving these are the exact known fixture bytes.
  bash "$dest/command.bytes" | cmp "$work/command.out" -
  python3 "$dest/code.bytes" | cmp "$work/code.out" -
  echo "PASS ${cols}x$rows: release and menu opening left the clipboard alone; both copy actions produced runnable source."
}

capture_copy 160 40 10 11 15 18
capture_copy 80 24 12 14 18 21
