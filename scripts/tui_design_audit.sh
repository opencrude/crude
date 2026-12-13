#!/usr/bin/env bash
# Phase 0 no-new-debt audit for the TUI design system.
# Fails if new hard-coded colors / forbidden width imports appear outside
# the frozen allowlist in docs/reference/bypass-manifest.json.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

# Missing tools must never turn an unexecuted search into a passing check.
command -v rg >/dev/null 2>&1 || {
  echo "error: ripgrep (rg) is required for the design audit" >&2
  exit 1
}

fail=0

echo "== TUI design audit =="

# Crude's own icons use the font preference, not emoji. Width calibration
# must still measure arbitrary user content. Only the launcher animates emoji.
emoji="$(rg -n '\p{Emoji_Presentation}|\x{fe0f}|\\U0001[fF]|\\u[fF][eE]0[fF]|[✓✗✕✦✧✎⌂⑂◆◇▧↶◐▪☐]' \
  --glob '*.go' --glob '!**/*test.go' --glob '!tui/rendering/width.go' tui agent/docconv)" || {
  status=$?
  if [[ $status -ne 1 ]]; then exit "$status"; fi
}
while IFS= read -r line; do
  [[ -n "$line" ]] || continue
  [[ "$line" =~ :[0-9]+:[[:space:]]*// ]] && continue
  case "${line//\\//}" in
    tui/screens/launcher/action_card.go:*'frames := [...]string{'*) ;;
    # Unicode fallback for Errand's filled and outlined Nerd Font stars.
    tui/theme/tokens.go:*'Errand:'*'"✦",'|tui/theme/tokens.go:*'ErrandWorking:'*'"✧",') ;;
    # These are symbols in a notebook's math, not controls.
    tui/screens/notebookview/latex_tables.go:*'symOrd("✓")'*|tui/screens/notebookview/latex_tables.go:*'symOrd("◇")'*) ;;
    *) echo "FAIL: use a Nerd Font icon with an ASCII or plain label fallback: $line"; fail=1 ;;
  esac
done <<< "$emoji"

# A pane rule is a mounted resize control, not a feature-painted column.
# The remaining strokes below are closed card outlines and a transient drop
# outline, not boundaries between panes. Inline labels and tree guides are
# not cell-based layout rules.
vertical_rules="$(rg -n 'BorderV\b|RoleSeparator\b|(NewCell|buf\.WriteString)\(.*[│┃║]' \
  --glob '*.go' --glob '!**/*test.go' tui/screens tui/viewmodel)" || {
  status=$?
  if [[ $status -ne 1 ]]; then exit "$status"; fi
}
while IFS= read -r line; do
  [[ -n "$line" ]] || continue
  case "${line//\\//}" in
    tui/screens/capabilitypicker/cards.go:*glyphs.BorderV*|\
    tui/screens/launcher/action_card.go:*FirstRune*g.BorderV*|\
    tui/viewmodel/main_pane_actions.go:*"cell.NewCell('│', edge, bg, 0)"*) ;;
    *) echo "FAIL: use ui.SplitDivider for pane rules: $line"; fail=1 ;;
  esac
done <<< "$vertical_rules"

# Rendering and message coalescing consume neutral events, never protocol adapters.
if rg -n '"crude/agent/provider(/[^"]*)?"' --glob '*.go' --glob '!*_test.go' \
  tui/chatprojection tui/screens/shellchat tui/rendering tui/ui tui/tui.go types/reasoning types/accounting types/activity; then
  echo "FAIL: provider dependency in rendering or neutral reasoning contracts"
  fail=1
else
  echo "OK: rendering and reasoning contracts have no provider imports"
fi
if rg -n '"crude/(tui|workspace|agent/(session|provider))(/[^"]*)?"' --glob '*.go' types/reasoning types/accounting types/activity; then
  echo "FAIL: neutral reasoning contract depends on a runtime layer"
  fail=1
else
  echo "OK: neutral reasoning contract is runtime-independent"
fi

# 1) Forbidden width libraries in tui/
if rg -n '"github.com/rivo/uniseg"' --glob '*.go' tui/ 2>/dev/null; then
  echo "FAIL: uniseg import in tui/"
  fail=1
else
  echo "OK: no uniseg imports in tui/"
fi

if rg -n '"github.com/mattn/go-runewidth"' --glob '*.go' tui/ 2>/dev/null; then
  echo "FAIL: runewidth import in tui/"
  fail=1
else
  echo "OK: no runewidth imports in tui/"
fi

# 2) go.mod replaces for terminal width pipeline
if ! grep -q 'replace charm.land/bubbletea/v2 => ./third_party/bubbletea' go.mod; then
  echo "FAIL: missing bubbletea replace"
  fail=1
else
  echo "OK: bubbletea replace present"
fi

if ! grep -q 'replace github.com/charmbracelet/x/ansi => ./third_party/xansi' go.mod; then
  echo "FAIL: missing xansi replace"
  fail=1
else
  echo "OK: xansi replace present"
fi

# 3) WidthMethod must stay GraphemeWidth
if ! rg -n 'WidthMethod\s*=\s*ansi\.GraphemeWidth' tui/rendering/width.go >/dev/null; then
  echo "FAIL: WidthMethod is not GraphemeWidth"
  fail=1
else
  echo "OK: WidthMethod = GraphemeWidth"
fi

# 4) Hard-coded lipgloss hex outside allowlist
# Allowlist directories/files from Phase 0 freeze
allow_hex=(
  'tui/theme/'
)

hex_hits="$(rg -n 'lipgloss\.Color\("#' --glob '*.go' --glob '!*_test.go' tui/ || true)"
if [[ -n "$hex_hits" ]]; then
  while IFS= read -r line; do
    path="${line%%:*}"
    path="${path//\\//}" # normalize Windows separators for allowlist matching
    allowed=0
    for a in "${allow_hex[@]}"; do
      case "$path" in
        $a*) allowed=1; break ;;
      esac
    done
    if [[ $allowed -eq 0 ]]; then
      echo "FAIL: new hard-coded lipgloss hex outside allowlist: $line"
      fail=1
    fi
  done <<< "$hex_hits"
  if [[ $fail -eq 0 ]]; then
    echo "OK: hard-coded hex only in allowlisted paths"
  fi
else
  echo "OK: no hard-coded lipgloss hex"
fi

# 4b) Raw truecolor / RGBA constructors outside theme (and tests).
# These bypass TokenSet and survive theme preset switches as fixed RGB strips.
allow_raw=(
  'tui/theme/'
  'tui/cell/'
  'tui/rendering/'
  # A software rasterizer: model and plot files carry their own colours.
  'tui/scene3d/'
)
raw_hits="$(rg -n 'NewTrueColor\(|color\.RGBA\{|cell\.Color\{[^}]*R:' --glob '*.go' --glob '!*_test.go' tui/ || true)"
if [[ -n "$raw_hits" ]]; then
  while IFS= read -r line; do
    path="${line%%:*}"
    path="${path//\\//}" # normalize Windows separators for allowlist matching
    allowed=0
    for a in "${allow_raw[@]}"; do
      case "$path" in
        $a*) allowed=1; break ;;
      esac
    done
    if [[ $allowed -eq 0 ]]; then
      echo "FAIL: raw colour constructor outside allowlist: $line"
      fail=1
    fi
  done <<< "$raw_hits"
  if [[ $fail -eq 0 ]]; then
    echo "OK: raw colour constructors only in allowlisted paths"
  fi
else
  echo "OK: no raw colour constructors outside allowlist"
fi

# 4c) Raw ANSI SGR outside the raw-ansi-sgr allowlist (manifest rule).
# Feature code must never emit raw \x1b[ sequences directly; it must paint
# through TokenSet/component cells or the rendering ANSI pipeline. This is
# the enforcement for the manifest's raw-ansi-sgr rule (previously
# declarative only; tui/ui/text_area.go raw \x1b[7m was caught by it).
allow_sgr=(
  'tui/cell/'
  'tui/compositor/'
  'tui/rendering/'
)
sgr_hits="$(rg -n '\\x1b\[' --glob '*.go' --glob '!*_test.go' tui/ || true)"
if [[ -n "$sgr_hits" ]]; then
  while IFS= read -r line; do
    path="${line%%:*}"
    path="${path//\\//}" # normalize Windows separators for allowlist matching
    allowed=0
    for a in "${allow_sgr[@]}"; do
      case "$path" in
        $a*) allowed=1; break ;;
      esac
    done
    if [[ $allowed -eq 0 ]]; then
      echo "FAIL: raw ANSI SGR outside allowlist: $line"
      fail=1
    fi
  done <<< "$sgr_hits"
  if [[ $fail -eq 0 ]]; then
    echo "OK: raw ANSI SGR only in allowlisted paths"
  fi
else
  echo "OK: no raw ANSI SGR outside allowlist"
fi

# 5) Foundation packages must have tests
for pkg in tui/cell tui/surface tui/compositor tui/ui; do
  if ! ls "$pkg"/*_test.go >/dev/null 2>&1; then
    echo "FAIL: $pkg has no tests"
    fail=1
  else
    echo "OK: $pkg has tests"
  fi
done

# 7) Legacy scrollbar package must stay deleted
if rg -n 'crude/tui/scrollbar' --glob '*.go' tui/ 2>/dev/null; then
  echo "FAIL: crude/tui/scrollbar import in tui/"
  fail=1
else
  echo "OK: no crude/tui/scrollbar imports"
fi
if [[ -d tui/scrollbar ]]; then
  echo "FAIL: tui/scrollbar directory still exists"
  fail=1
else
  echo "OK: tui/scrollbar package absent"
fi
if rg -n 'scrollbar_ansi' --glob '*.go' tui/ 2>/dev/null; then
  echo "FAIL: deleted scrollbar_ansi reference in tui/ Go sources"
  fail=1
else
  echo "OK: no scrollbar_ansi imports in tui/"
fi

# 7b) Legacy components package must stay deleted
if rg -n 'crude/tui/components' --glob '*.go' tui/ 2>/dev/null; then
  echo "FAIL: crude/tui/components import in tui/"
  fail=1
else
  echo "OK: no crude/tui/components imports"
fi
if [[ -d tui/components ]]; then
  echo "FAIL: tui/components directory still exists"
  fail=1
else
  echo "OK: tui/components package absent"
fi
if rg -n 'RenderFilterLine|FilterPaintOptions' --glob '*.go' tui/ 2>/dev/null; then
  echo "FAIL: deleted RenderFilterLine API still referenced in tui/"
  fail=1
else
  echo "OK: no RenderFilterLine references in tui/"
fi

# 8) subpane_render.go must stay native (no lipgloss/raw SGR)
if rg -n 'lipgloss|\\x1b\[' tui/viewmodel/subpane_render.go 2>/dev/null; then
  echo "FAIL: lipgloss/raw SGR in subpane_render.go"
  fail=1
else
  echo "OK: subpane_render.go native-only"
fi

# 9) deleted TabVertical APIs must stay gone
if rg -n 'TabVertical|VTabBarWidth|hitTestVertical' --glob '*.go' tui/ 2>/dev/null; then
  echo "FAIL: deleted vertical tab APIs still referenced in tui/"
  fail=1
else
  echo "OK: TabVertical residue absent"
fi

# Fixed action strips must route through their mounted controls. Pointer
# gestures in collection bodies are separate and are not subject to this gate.
if rg -n 'EventMouse(Click|Motion)|Mouse(Click|Motion)Msg|type segmentHit' \
  tui/screens/shellheader/header.go tui/screens/shellfooter/footer.go \
  tui/screens/activitybar/bar.go tui/screens/problems/status.go; then
  echo "FAIL: an action strip routes pointer input outside shared controls"
  fail=1
else
  echo "OK: action strips do not own pointer routing"
fi

# Bracketed buttons come from ui.Button/RowButton, not screen painters.
if rg -n 'WriteString\([^[:cntrl:]]*"\[ " *\+' --glob '*.go' --glob '!*_test.go' tui/screens tui/viewmodel; then
  echo "FAIL: a screen paints button brackets outside shared controls"
  fail=1
else
  echo "OK: screen painters use shared button chrome"
fi

# 10) Manifest present
if [[ ! -f docs/reference/bypass-manifest.json ]]; then
  echo "FAIL: missing docs/reference/bypass-manifest.json"
  fail=1
else
  echo "OK: bypass manifest present"
fi

# 11) Three-layer boundary: workspace/ must never import crude/tui
# Parse actual imports, including test files. Text search falsely matches the
# boundary test's forbidden-path literals and cannot distinguish code from imports.
if go test ./workspace -run '^TestWorkspaceDoesNotOwnShellSelectionOrTerminalRuntime$' -count=1; then
  echo "OK: workspace/ has no crude/tui imports"
else
  echo "FAIL: workspace/ three-layer or shell ownership boundary violated"
  fail=1
fi

if [[ $fail -ne 0 ]]; then
  echo "== AUDIT FAILED =="
  exit 1
fi
echo "== AUDIT PASSED =="
