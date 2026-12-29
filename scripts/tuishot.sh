#!/usr/bin/env bash
# Launch crude in a dedicated terminal window, drive it with keys/mouse, and
# screenshot after each step. Always kills the window on exit.
#
# Usage: scripts/tuishot.sh <outdir> [step ...]
#
# Steps:
#   key:<xdotool-key-spec>    key:ctrl+alt+p  key:Down  key:Escape  key:shift+Down
#   quit:<key-spec>          expected clean product exit; must be the final step.
#                            The real product quits on ctrl+q. A compiled
#                            fixture test binary binds its own chord, often F9.
#   await-exit              wait for an autonomous journey's clean exit (last step)
#   await:<literal line>    wait for this exact line in CRUDE_CAPTURE_EVIDENCE
#   video:start ... video:stop  record intervening steps to native-window.mp4
#   record:<seconds>        lossless native video of this exact window, 1–120 s (FFMPEG_BIN)
#   type:<literal text>       type:main.go
#   click:<col>,<row>[,<btn>] cell coords, btn 1=left 2=mid 3=right 4=whlup 5=whldn
#   doubleclick:<col>,<row>   two left clicks 120 ms apart at one cell
#   move:<col>,<row>          move pointer only (hover test)
#   down:<col>,<row>          hold left button (stationary drag acceptance)
#   up:<col>,<row>            release left button at the final endpoint
#   drag:<c1>,<r1>,<c2>,<r2>[,alt]  press, move, shot mid-drag, release, shot
#   dragburst:<c1>,<r1>,<c2>,<r2>,<steps> flood motion without sleeps
#   wheel:<col>,<row>,<n>     n wheel-down clicks (negative = up) at cell
#   wheelburst:<col>,<row>,<n>,<delay-ms>   send a paced burst without screenshots between clicks
#   hwheel:<col>,<row>,<n>    n wheel-right clicks (negative = left) at cell
#   sleep:<seconds>
#   shot[:label]              extra screenshot
#
# Env: COLS ROWS PAINT_WAIT STEP_WAIT FONT_SIZE CRUDE_ARGS CRUDE_CWD KEEP_OPEN
# TERMINAL=alacritty|kitty|tilix|wezterm|ghostty|konsole|kwi selects the
# emulator (default alacritty). kwi is the KDE Flatpak (org.kde.kwi).
# WEZTERM_BIN may select a portable wezterm-gui binary.
# WEZTERM_CONFIG may select the installed Crude GUI configuration for acceptance.
# GHOSTTY_BIN and GHOSTTY_CONFIG may select the portable Ghostty and its profile.
# CRUDE_BIN may select a prebuilt, deterministic visual acceptance test binary.
# IMPORT_BIN may select ImageMagick's import; otherwise the one on PATH runs.
# An isolated CRUDE_HOME must be a real short directory, not a symlink to a
# long path: the core canonicalizes it before creating its Unix socket.
set -uo pipefail

OUTDIR="${1:?usage: tuishot.sh <outdir> [step ...]}"
shift || true

COLS="${COLS:-200}"
ROWS="${ROWS:-50}"
PAINT_WAIT="${PAINT_WAIT:-3}"
STEP_WAIT="${STEP_WAIT:-0.7}"
FONT_SIZE="${FONT_SIZE:-9}"
CRUDE_ARGS="${CRUDE_ARGS:-}"
KEEP_OPEN="${KEEP_OPEN:-0}"
# A retained marker from an older run cannot satisfy this capture's waits.
if [ -n "${CRUDE_CAPTURE_EVIDENCE:-}" ] && [ -s "$CRUDE_CAPTURE_EVIDENCE" ]; then
  echo 'ERROR: use an empty or new CRUDE_CAPTURE_EVIDENCE file for this capture' >&2
  exit 1
fi
TERMINAL="${TERMINAL:-alacritty}"
case "$TERMINAL" in alacritty|kitty|tilix|wezterm|ghostty|konsole|kwi) ;; *) echo "ERROR: unsupported capture terminal: $TERMINAL" >&2; exit 1 ;; esac
if [ -z "${TERM_NAME:-}" ]; then
  case "$TERMINAL" in alacritty) TERM_NAME=alacritty ;; kitty) TERM_NAME=xterm-kitty ;; ghostty) TERM_NAME=xterm-ghostty ;; tilix|wezterm|konsole|kwi) TERM_NAME=xterm-256color ;; esac
fi

REPO="$(cd "$(dirname "$0")/.." && pwd)"
CRUDE_CWD="${CRUDE_CWD:-$REPO}"
# Fail before opening a terminal when an isolated profile cannot host a core.
# The canonical socket address is bounded by the smallest supported Unix limit.
if [ -n "${CRUDE_HOME:-}" ]; then
  mkdir -p "$CRUDE_HOME/.crude" || exit 1
  DATA_DIR="$(cd "$CRUDE_HOME/.crude" && pwd -P)"
  SOCKET="$DATA_DIR/corewire/core.sock"
  if [ "${#SOCKET}" -gt 103 ]; then
    echo "ERROR: canonical core socket path exceeds 103 bytes: $SOCKET" >&2
    echo 'Use a real short profile directory (mktemp -d /tmp/crude-shot-XXXXXX); a symlink does not shorten the canonical path.' >&2
    exit 1
  fi
fi

# Evidence belongs to session scratch; only the socket-bound CRUDE_HOME needs
# a separate real short directory on Unix. Give each capture private logs.
WORK="$(mktemp -d "${CRUDE_TEMP_DIR:-/tmp}/crude-tuishot-XXXXXX")" || exit 1
BIN="${CRUDE_BIN:-$WORK/crude}"
LOG="$WORK/crude.log"
LAUNCH="$WORK/launch.sh"

WIN_ID=""
CAPTURE_PID=""
POINTER_DOWN=0
POINTER_MOD=""
VIDEO_PID=""
cleanup() {
  [ -n "$POINTER_MOD" ] && xdotool keyup "$POINTER_MOD" 2>/dev/null
  [ "$POINTER_DOWN" = "1" ] && xdotool mouseup 1 2>/dev/null
  if [ -n "$VIDEO_PID" ]; then
    kill "$VIDEO_PID" 2>/dev/null || true
    wait "$VIDEO_PID" 2>/dev/null || true
  fi
  if [ "$KEEP_OPEN" = "1" ]; then
    echo "KEEP_OPEN=1: capture window and logs kept; close the window and remove $WORK after review" >&2
    return 0
  fi
  [ -n "$WIN_ID" ] && xdotool windowkill "$WIN_ID" 2>/dev/null
  if [ -n "$CAPTURE_PID" ]; then
    kill "$CAPTURE_PID" 2>/dev/null || true
    wait "$CAPTURE_PID" 2>/dev/null || true
  fi
  # The work directory holds the built binary and the private logs. A capture
  # that fails still owns it, so every exit removes it unless KEEP_OPEN is set.
  case "${WORK:-}" in
    */crude-tuishot-*) [ -d "$WORK" ] && rm -rf "$WORK" ;;
  esac
  return 0
}
trap cleanup EXIT

mkdir -p "$WORK" "$OUTDIR"
: > "$LOG"

IMPORT="${IMPORT_BIN:-$(command -v import || true)}"
if [[ -z "$IMPORT" || ! -x "$IMPORT" ]]; then
  echo 'ERROR: ImageMagick import not found; set IMPORT_BIN' >&2
  exit 1
fi
export DISPLAY="${DISPLAY:-:0}"

if [ -n "${CRUDE_BIN:-}" ]; then
  [ -x "$BIN" ] || { echo "CRUDE_BIN is not executable"; exit 1; }
else
echo "== building crude =="
# Embedded terminal needs libghostty-vt (cgo). Source the pin env so
# CGO_ENABLED=1 even when the parent shell disabled it.
# shellcheck disable=SC1091
( cd "$REPO" && . scripts/libghostty_env.sh && go build -o "$BIN" . ) || { echo "BUILD FAILED"; exit 1; }
fi

# NO_COLOR is inherited from some parent shells (e.g. Cursor's, which also sets
# TERM=dumb). Bubble Tea's colorprofile maps NO_COLOR to Ascii and strips every
# colour, which silently invalidates screenshots as colour evidence. Clear it.
# Crude starts only after the driver placed and sized the window, and records
# the grid it really got: pointer cells come from that grid, not the request.
GO="$WORK/go"
GRID="$WORK/grid"
# Some emulators start the command in a fresh environment (Kwi's Flatpak runs
# it on the host through a portal). Carry every CRUDE_* variable explicitly so
# a capture can never attach to the developer's own profile and core.
CRUDE_ENV="$(for name in $(compgen -e | grep '^CRUDE_'); do printf 'export %s=%q\n' "$name" "${!name}"; done)"
cat > "$LAUNCH" <<EOF
#!/usr/bin/env bash
$CRUDE_ENV
unset NO_COLOR CLICOLOR NO_COLOUR
export CRUDE_TUISHOT=1
export COLORTERM=truecolor
export TERM=${TERM_NAME:-alacritty}
cd "$CRUDE_CWD" || exit 1
i=0
while [ ! -e "$GO" ] && [ \$i -lt 300 ]; do sleep 0.05; i=\$((i + 1)); done
stty size > "$GRID.tmp" && mv "$GRID.tmp" "$GRID"
"$BIN" $CRUDE_ARGS 2>>"$LOG"
echo "CRUDE-EXITED rc=\$?" >>"$LOG"
sleep 900
EOF
chmod +x "$LAUNCH"

# Separate emulator processes never attach to a user's existing terminal. Borderless
# zero-padding grids keep pointer coordinates relative to the captured window.
case "$TERMINAL" in
alacritty)
alacritty --class CrudeShot,CrudeShot \
  -o "window.opacity=1.0" \
  -o "window.blur=false" \
  -o "window.decorations=\"none\"" \
  -o "window.dynamic_padding=false" \
  -o "window.padding.x=0" \
  -o "window.padding.y=0" \
  -o "window.dimensions.columns=$COLS" \
  -o "window.dimensions.lines=$ROWS" \
  -o "window.startup_mode=\"Windowed\"" \
  -o "font.size=$FONT_SIZE" \
  -o "cursor.style.blinking=\"Off\"" \
  -o "env.TERM=\"${TERM_NAME:-alacritty}\"" \
  -o "env.COLORTERM=\"truecolor\"" \
  -o "env.NO_COLOR=\"\"" \
  -e "$LAUNCH" >>"$WORK/terminal.log" 2>&1 &
;;
kitty)
kitty --class CrudeShot --name CrudeShot \
  -o remember_window_size=no -o "initial_window_width=${COLS}c" \
  -o "initial_window_height=${ROWS}c" -o "font_size=$FONT_SIZE" \
  -o window_padding_width=0 -o window_margin_width=0 \
  -o hide_window_decorations=yes -o background_opacity=1 \
  "$LAUNCH" >>"$WORK/terminal.log" 2>&1 &
;;
tilix)
# --new-process is essential: capture teardown must not own a user's Tilix server.
tilix --new-process --name=CrudeShot --class=CrudeShot --title=CrudeShot \
  --window-style=borderless --geometry="${COLS}x${ROWS}" \
  -e "$LAUNCH" >>"$WORK/terminal.log" 2>&1 &
;;
wezterm)
# Do not load user key bindings or connect to an existing GUI/mux process.
# X11 is required by this driver's exact-window XTEST and screenshot path.
WEZTERM_CONFIG_ARGS=(--skip-config)
if [ -n "${WEZTERM_CONFIG:-}" ]; then
  WEZTERM_CONFIG_ARGS=(--config-file "$WEZTERM_CONFIG")
fi
"${WEZTERM_BIN:-wezterm-gui}" "${WEZTERM_CONFIG_ARGS[@]}" \
  --config "enable_wayland=false" \
  --config "enable_tab_bar=false" \
  --config "window_decorations='NONE'" \
  --config "window_padding={left=0,right=0,top=0,bottom=0}" \
  --config "initial_cols=$COLS" --config "initial_rows=$ROWS" \
  --config "font_size=$FONT_SIZE" \
  --config "check_for_updates=false" \
  start --always-new-process --no-auto-connect --class CrudeShot --position 0,0 \
  -- "$LAUNCH" >>"$WORK/terminal.log" 2>&1 &
;;
ghostty)
# A separate GTK instance never joins a user's running Ghostty. The default
# capture loads no user configuration; GHOSTTY_CONFIG names one explicitly.
GHOSTTY_CONFIG_ARGS=(--config-default-files=false)
if [ -n "${GHOSTTY_CONFIG:-}" ]; then
  GHOSTTY_CONFIG_ARGS+=(--config-file="$GHOSTTY_CONFIG")
else
  # Like Crude Window, deliver shortcuts to Crude. In particular Ctrl+comma
  # must not launch an external editor for Ghostty's configuration.
  GHOSTTY_CONFIG_ARGS+=(--keybind=clear)
fi
"${GHOSTTY_BIN:-ghostty}" "${GHOSTTY_CONFIG_ARGS[@]}" --gtk-single-instance=false \
  --class=dev.crude.CrudeShot --x11-instance-name=CrudeShot \
  --window-decoration=none --window-padding-x=0 --window-padding-y=0 \
  --window-width="$COLS" --window-height="$ROWS" --font-size="$FONT_SIZE" \
  --background-opacity=1 --cursor-style-blink=false --resize-overlay=never \
  --confirm-close-surface=false --quit-after-last-window-closed=true \
  -e "$LAUNCH" >>"$WORK/terminal.log" 2>&1 &
;;
kwi)
# The Flatpak runs the command on the host. Its window belongs to a sandboxed
# PID, so the driver resolves the one new kwi window instead (below).
KWI_BEFORE="$(xdotool search --onlyvisible --class '^kwi$' 2>/dev/null | sort -u | tr '\n' ' ')"
flatpak run org.kde.kwi -e "$LAUNCH" >>"$WORK/terminal.log" 2>&1 &
;;
konsole)
# --separate never joins a user's running Konsole. Profile properties keep the
# user's default profile, including its own BiDi rendering choice.
konsole --separate --hide-menubar --hide-tabbar --name CrudeShot \
  -p "TerminalColumns=$COLS" -p "TerminalRows=$ROWS" \
  -p "Font=JetBrainsMono Nerd Font,$FONT_SIZE,-1,5,400,0,0,0,0,0,0,0,0,0,0,1" \
  -p "TerminalMargin=0" -p "BlinkingCursorEnabled=false" \
  -e "$LAUNCH" >>"$WORK/terminal.log" 2>&1 &
;;
esac
CAPTURE_PID=$!

# Ignore an emulator's short-lived startup window. Resolve only visible windows
# owned by this dedicated process, then validate geometry before committing the
# exact target. Never fall back to a user window with a matching class.
GEOMETRY=""
for _ in $(seq 1 100); do
  while read -r candidate; do
    [ -n "$candidate" ] || continue
    if [ "$TERMINAL" = kwi ]; then
      case " $KWI_BEFORE " in *" $candidate "*) continue ;; esac
    else
      owner=$(xdotool getwindowpid "$candidate" 2>/dev/null || true)
      [ "$owner" = "$CAPTURE_PID" ] || continue
    fi
    geometry=$(xdotool getwindowgeometry --shell "$candidate" 2>/dev/null) || continue
    [ -n "$geometry" ] || continue
    WIN_ID="$candidate"
    GEOMETRY="$geometry"
  done < <(
    if [ "$TERMINAL" = kwi ]; then
      xdotool search --onlyvisible --class '^kwi$' 2>/dev/null
    else
      { xdotool search --onlyvisible --class "CrudeShot"; xdotool search --onlyvisible --classname "CrudeShot"; } 2>/dev/null
    fi | sort -u || true)
  [ -n "$WIN_ID" ] && break
  kill -0 "$CAPTURE_PID" 2>/dev/null || { echo 'ERROR: dedicated capture terminal exited during startup'; tail -20 "$WORK/terminal.log"; exit 1; }
  sleep 0.15
done
[ -n "$WIN_ID" ] || { echo "ERROR: no window"; tail -20 "$WORK/terminal.log"; exit 1; }

# Pin to 0,0, raise above the desktop panel, and keep it there.
xdotool windowmove "$WIN_ID" 0 0 2>/dev/null
wmctrl -i -r "$WIN_ID" -b add,above 2>/dev/null
xdotool windowraise "$WIN_ID" 2>/dev/null
xdotool windowactivate --sync "$WIN_ID" 2>/dev/null
sleep 0.3

if [ "$TERMINAL" = kwi ]; then
  # Kwi has no grid option: size the window, then read the grid it produced.
  xdotool windowsize --sync "$WIN_ID" $((COLS * 8)) $((ROWS * 18)) 2>/dev/null
  sleep 0.5
fi
GEOMETRY=$(xdotool getwindowgeometry --shell "$WIN_ID" 2>/dev/null) || { echo 'ERROR: dedicated capture window disappeared before geometry'; exit 1; }
eval "$GEOMETRY"
: > "$GO"
for _ in $(seq 1 200); do [ -s "$GRID" ] && break; sleep 0.05; done
if read -r GRID_ROWS GRID_COLS < "$GRID" 2>/dev/null && [ "${GRID_COLS:-0}" -gt 0 ] && [ "${GRID_ROWS:-0}" -gt 0 ]; then
  if [[ "$GRID_COLS" != "$COLS" || "$GRID_ROWS" != "$ROWS" ]]; then
    echo "note: terminal grid is ${GRID_COLS}x${GRID_ROWS}, requested ${COLS}x${ROWS}"
  fi
  COLS=$GRID_COLS
  ROWS=$GRID_ROWS
else
  echo 'ERROR: the capture terminal did not report its grid' >&2
  exit 1
fi
CW=$((WIDTH / COLS))
CH=$((HEIGHT / ROWS))
echo "win=$WIN_ID geom=${WIDTH}x${HEIGHT}+${X}+${Y} cell=${CW}x${CH} grid=${COLS}x${ROWS}"
if [[ "$CW" -le 0 || "$CH" -le 0 ]]; then
  echo "ERROR: bad cell size"
  exit 1
fi

# Use client-relative pixels for pointer input, exactly like the screenshot.
# Reparenting window managers can include the decoration offset twice in
# xdotool getwindowgeometry's screen X/Y. Let X translate from WIN_ID itself.
px() { echo $(( $1 * CW + CW / 2 )); }
py() { echo $(( $1 * CH + CH / 2 )); }

sleep "$PAINT_WAIT"

assert_running() {
  if grep -q '^CRUDE-EXITED ' "$LOG"; then
    echo "ERROR: Crude exited; refusing further input or screenshots" >&2
    tail -30 "$LOG" >&2
    exit 1
  fi
  if ! kill -0 "$CAPTURE_PID" 2>/dev/null; then
    echo "ERROR: capture terminal exited" >&2
    exit 1
  fi
}

N=0
shot() {
  assert_running
  N=$((N + 1))
  xdotool windowraise "$WIN_ID" 2>/dev/null
  local p
  p="$(printf '%s/%02d-%s.png' "$OUTDIR" "$N" "${1:-shot}")"
  if "$IMPORT" -window "$WIN_ID" "$p" 2>/dev/null; then echo "saved $p"; else echo "SHOT FAILED $p" >&2; exit 1; fi
}
slug() { printf '%s' "$1" | tr -c 'a-zA-Z0-9' '_' | cut -c1-22; }
# GTK/VTE intentionally ignores XSendEvent key injection. Activate and fence the
# exact dedicated window, then use XTEST, the same input route as a real key.
# Never send a key if focus changed to an unrelated desktop window.
focus_keys() {
  xdotool windowactivate --sync "$WIN_ID"
  [ "$(xdotool getactivewindow)" = "$WIN_ID" ] || { echo 'ERROR: capture window lost keyboard focus' >&2; exit 1; }
}
send_key() {
  local chord="$1" symbol="${1##*+}" code
  # xdotool can synthesize Shift and switch keyboard groups for a symbol
  # that also has a base key. With US + Persian, Ctrl+comma then becomes
  # Ctrl+Shift+U (GTK Unicode input). Use the base key for shortcuts only.
  if [[ "$chord" == *+* && "$symbol" != [0-9]* ]] && command -v xmodmap >/dev/null; then
    code=$(xmodmap -pke | awk -v sym="$symbol" '$1 == "keycode" && $4 == sym && !code {code=$2} END {print code}') || exit 1
    if [[ "$code" =~ ^[0-9]+$ ]]; then chord="${chord%+*}+$code"; fi
  fi
  focus_keys
  xdotool key --clearmodifiers "$chord" || exit 1
}
await_exit() {
  for _ in $(seq 1 300); do
    grep -q '^CRUDE-EXITED ' "$LOG" && break
    sleep 0.1
  done
  grep -q '^CRUDE-EXITED rc=0$' "$LOG" || {
    echo 'ERROR: expected clean product exit was not observed' >&2
    echo 'The quit key did not exit the product. The real product quits on ctrl+q; a fixture test binary uses its own chord, often F9.' >&2
    tail -30 "$LOG" >&2
    exit 1
  }
  echo 'verified expected clean product exit'
}

# Native acceptance can publish an observation before the next input is safe.
# Wait for its explicit ready marker instead of guessing at async receipt timing.
await_evidence() {
  local marker="$1" evidence="${CRUDE_CAPTURE_EVIDENCE:-}"
  if [[ -z "$evidence" || -z "$marker" ]]; then
    echo 'ERROR: await requires CRUDE_CAPTURE_EVIDENCE and a marker' >&2
    exit 1
  fi
  for _ in $(seq 1 600); do
    assert_running
    if [ -f "$evidence" ] && grep -Fqx -- "$marker" "$evidence"; then
      echo "verified evidence: $marker"
      return 0
    fi
    sleep 0.05
  done
  echo "ERROR: capture did not publish: $marker" >&2
  exit 1
}

# Keep the existing lossless record:N for frame analysis. This interactive
# recording uses the same dedicated XID but produces a portable H.264 file.
start_video() {
  local ffmpeg="${FFMPEG_BIN:-ffmpeg}" video="$OUTDIR/native-window.mp4"
  if [ -n "$VIDEO_PID" ] || [ -e "$video" ]; then
    echo 'ERROR: refusing to overwrite native video evidence' >&2
    return 1
  fi
  command -v "$ffmpeg" >/dev/null || { echo 'ERROR: video capture needs ffmpeg' >&2; return 1; }
  mkfifo "$WORK/recorder" || return 1
  exec {VIDEO_INPUT}<>"$WORK/recorder" || return 1
  "$ffmpeg" -hide_banner -loglevel error -n -stats_period 0.1 -progress "$WORK/frames" \
    -f x11grab -draw_mouse 0 -framerate 60 -window_id "$WIN_ID" -i "$DISPLAY" \
    -t 120 -an -vf 'pad=ceil(iw/2)*2:ceil(ih/2)*2' -c:v libx264 -preset ultrafast \
    -crf 15 -threads 2 -pix_fmt yuv420p -fps_mode vfr -movflags +faststart "$video" \
    <&"$VIDEO_INPUT" >"$OUTDIR/recording.log" 2>&1 &
  VIDEO_PID=$!
  for ((attempt=0;attempt<200;attempt++)); do
    assert_running
    kill -0 "$VIDEO_PID" 2>/dev/null || break
    grep -q '^frame=[1-9]' "$WORK/frames" 2>/dev/null && return 0
    sleep .05
  done
  echo 'ERROR: no frame from the dedicated X11 window' >&2
  tail -10 "$OUTDIR/recording.log" >&2
  return 1
}

stop_video() {
  if [ -z "$VIDEO_PID" ] || ! kill -0 "$VIDEO_PID" 2>/dev/null; then
    echo 'ERROR: no active video recording' >&2
    return 1
  fi
  echo q >&"$VIDEO_INPUT"
  exec {VIDEO_INPUT}>&-
  for ((attempt=0;attempt<200;attempt++)); do
    kill -0 "$VIDEO_PID" 2>/dev/null || break
    sleep .05
  done
  if kill -0 "$VIDEO_PID" 2>/dev/null; then echo 'ERROR: video finalization timed out' >&2; return 1; fi
  wait "$VIDEO_PID" || { VIDEO_PID=""; echo 'ERROR: video recording failed' >&2; return 1; }
  VIDEO_PID=""
  [ -s "$OUTDIR/native-window.mp4" ] || { echo 'ERROR: empty video recording' >&2; return 1; }
  echo "saved $OUTDIR/native-window.mp4"
}

shot boot

for step in "$@"; do
  [ "$step" = await-exit ] || assert_running
  case "$step" in
    video:start) start_video || exit 1 ;;
    video:stop) stop_video || exit 1 ;;
    quit:*)
      [ -z "$VIDEO_PID" ] || { echo 'ERROR: missing video:stop' >&2; exit 1; }
      [ "$step" = "${!#}" ] || { echo 'ERROR: quit must be the final capture step' >&2; exit 1; }
      spec="${step#quit:}"
      send_key "$spec"
      await_exit
      ;;
    await-exit)
      [ "$step" = "${!#}" ] || { echo 'ERROR: await-exit must be the final capture step' >&2; exit 1; }
      await_exit
      ;;
    await:*)
      marker="${step#await:}"
      await_evidence "$marker"
      sleep "$STEP_WAIT"; shot "await-$(slug "$marker")"
      ;;
    record:*)
      [ -z "$VIDEO_PID" ] || { echo 'ERROR: video recording already started' >&2; exit 1; }
      duration="${step#record:}"
      # A movie must last until the language servers have recovered from a
      # mass change, which can take a minute; lossless video is about 10 MB
      # per second.
      if [[ ! "$duration" =~ ^[0-9]+$ ]] || [ "$duration" -lt 1 ] || [ "$duration" -gt 120 ]; then
        echo 'ERROR: record duration must be 1–120 seconds' >&2
        exit 1
      fi
      ffmpeg="${FFMPEG_BIN:-ffmpeg}"
      command -v "$ffmpeg" >/dev/null || { echo 'ERROR: ffmpeg is required for exact-window video' >&2; exit 1; }
      video="$OUTDIR/native-window.mkv"
      [ ! -e "$video" ] || { echo 'ERROR: refusing to overwrite native video evidence' >&2; exit 1; }
      "$ffmpeg" -hide_banner -loglevel error -n -f x11grab -draw_mouse 0 -framerate 60 -window_id "$WIN_ID" -i "$DISPLAY" \
        -t "$duration" -c:v ffv1 -level 1 -threads 1 "$video" > "$OUTDIR/native-window-video.log" 2>&1 &
      VIDEO_PID=$!
      wait "$VIDEO_PID" || { VIDEO_PID=""; echo 'ERROR: native-window recording failed' >&2; tail -20 "$OUTDIR/native-window-video.log" >&2; exit 1; }
      VIDEO_PID=""
      echo "saved $video; native window=$WIN_ID, 60 Hz capture, review actual frame timestamps"
      ;;
    key:*)
      spec="${step#key:}"
      send_key "$spec"
      sleep "$STEP_WAIT"; shot "key-$(slug "$spec")" ;;
    type:*)
      txt="${step#type:}"
      focus_keys
      xdotool type --clearmodifiers --delay 45 -- "$txt"
      sleep "$STEP_WAIT"; shot "type-$(slug "$txt")" ;;
    click:*)
      IFS=',' read -r c r b <<<"${step#click:}"
      b="${b:-1}"
      xdotool mousemove --sync --window "$WIN_ID" "$(px "$c")" "$(py "$r")" click --clearmodifiers "$b"
      sleep "$STEP_WAIT"; shot "click-${c}_${r}_${b}" ;;
    doubleclick:*)
      IFS=',' read -r c r <<<"${step#doubleclick:}"
      xdotool mousemove --sync --window "$WIN_ID" "$(px "$c")" "$(py "$r")" click --clearmodifiers --repeat 2 --delay 120 1
      sleep "$STEP_WAIT"; shot "doubleclick-${c}_${r}" ;;
    move:*)
      IFS=',' read -r c r <<<"${step#move:}"
      xdotool mousemove --sync --window "$WIN_ID" "$(px "$c")" "$(py "$r")"
      sleep "$STEP_WAIT"; shot "move-${c}_${r}" ;;
    down:*)
      IFS=',' read -r c r <<<"${step#down:}"
      xdotool mousemove --sync --window "$WIN_ID" "$(px "$c")" "$(py "$r")" mousedown 1
      POINTER_DOWN=1
      sleep "$STEP_WAIT"; shot "down-${c}_${r}" ;;
    up:*)
      IFS=',' read -r c r <<<"${step#up:}"
      # --sync waits for motion even when this is the already-held coordinate;
      # do not delay release until an unrelated desktop pointer event arrives.
      xdotool mousemove --window "$WIN_ID" "$(px "$c")" "$(py "$r")" mouseup 1
      POINTER_DOWN=0
      sleep "$STEP_WAIT"; shot "up-${c}_${r}" ;;
    wheel:*)
      IFS=',' read -r c r n <<<"${step#wheel:}"
      btn=5; [ "${n:-1}" -lt 0 ] && { btn=4; n=$(( -n )); }
      xdotool mousemove --sync --window "$WIN_ID" "$(px "$c")" "$(py "$r")"
      for _ in $(seq 1 "${n:-1}"); do xdotool click --clearmodifiers "$btn"; sleep 0.05; done
      sleep "$STEP_WAIT"; shot "wheel-${c}_${r}_${btn}" ;;
    wheelburst:*)
      IFS=',' read -r c r n delay <<<"${step#wheelburst:}"
      btn=5; [ "$n" -lt 0 ] && { btn=4; n=$(( -n )); }
      xdotool mousemove --sync --window "$WIN_ID" "$(px "$c")" "$(py "$r")" || exit 1
      xdotool click --clearmodifiers --repeat "$n" --delay "$delay" "$btn" || exit 1
      sleep "$STEP_WAIT"; shot "wheelburst-${c}_${r}_${btn}" ;;
    hwheel:*)
      IFS=',' read -r c r n <<<"${step#hwheel:}"
      btn=7; [ "${n:-1}" -lt 0 ] && { btn=6; n=$(( -n )); }
      xdotool mousemove --sync --window "$WIN_ID" "$(px "$c")" "$(py "$r")"
      for _ in $(seq 1 "${n:-1}"); do xdotool click --clearmodifiers "$btn"; sleep 0.03; done
      sleep "$STEP_WAIT"; shot "hwheel-${c}_${r}_${btn}" ;;
    drag:*)
      IFS=',' read -r c1 r1 c2 r2 mod <<<"${step#drag:}"
      case "${mod:-}" in ''|alt) ;; *) echo "unsupported drag modifier: $mod" >&2; exit 1;; esac
      focus_keys
      xdotool keyup alt+shift+ctrl
      POINTER_MOD="${mod:-}"
      [ -z "$POINTER_MOD" ] || xdotool keydown "$POINTER_MOD"
      xdotool mousemove --sync --window "$WIN_ID" "$(px "$c1")" "$(py "$r1")" mousedown 1
      POINTER_DOWN=1
      sleep 0.25
      xdotool mousemove --sync --window "$WIN_ID" "$(px "$c2")" "$(py "$r2")"
      sleep 0.25; shot "dragheld-${c1}_${r1}-${c2}_${r2}"
      xdotool mouseup 1
      POINTER_DOWN=0
      [ -z "$POINTER_MOD" ] || xdotool keyup "$POINTER_MOD"
      POINTER_MOD=""
      sleep "$STEP_WAIT"; shot "drag-${c1}_${r1}-${c2}_${r2}" ;;
    dragburst:*)
      IFS=',' read -r c1 r1 c2 r2 steps <<<"${step#dragburst:}"
      steps="${steps:-100}"
      xdotool mousemove --sync --window "$WIN_ID" "$(px "$c1")" "$(py "$r1")" mousedown 1
      for i in $(seq 1 "$steps"); do
        c=$(( c1 + (c2-c1)*i/steps )); r=$(( r1 + (r2-r1)*i/steps ))
        xdotool mousemove --window "$WIN_ID" "$(px "$c")" "$(py "$r")"
      done
      xdotool mouseup 1
      sleep "$STEP_WAIT"; shot "dragburst-${c1}_${r1}-${c2}_${r2}" ;;
    sleep:*) sleep "${step#sleep:}" ;;
    shot) shot extra ;;
    shot:*) shot "$(slug "${step#shot:}")" ;;
    *) echo "unknown step: $step" ;;
  esac
done

[ -z "$VIDEO_PID" ] || { echo 'ERROR: missing video:stop' >&2; exit 1; }
echo "== crude stderr tail =="
tail -30 "$LOG"
