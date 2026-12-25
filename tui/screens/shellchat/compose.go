package shellchat

import (
	"strings"

	"crude/tui/chatprojection"
	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/ui"
)

// PaneGutterState carries per-pane scroll metadata for native nested gutter
// paint and input on shellchat.Screen.
type PaneGutterState struct {
	Scroll  *ui.ScrollModel
	TrackH  int
	Visible bool
}

// ComposeParams carries MessageList render output plus scrollbar/subpane
// nesting state needed to build chat rows (pad + content + nested pane gutters).
// Main chat scrollbar paint/drag is owned by ui.ScrollbarControl; rows reserve
// gutter width but never embed scrollbar glyphs (native paint only).
type ComposeParams struct {
	RawLines      []string
	InnerW        int
	PadLR         int
	Theme         *theme.Theme
	NestingLevel  int
	MainSBVisible bool // the content is taller than the view, so its scrollbar shows
	SBInMargin    bool // the scrollbar stands in the side margin and takes no column of the rows
	PaneLineMap   []chatprojection.PaneLineInfo
	PaneGutters   map[string]PaneGutterState
}

type composeCtx struct {
	padW      int
	rowInnerW int // InnerW minus external main gutter
	paneSBW   int
	paneGapW  int
}

func buildComposeCtx(p ComposeParams) composeCtx {
	innerW := max(0, p.InnerW)
	padW := max(0, p.PadLR)
	nestingLevel := max(0, p.NestingLevel)

	mainGutter := 0
	if p.MainSBVisible && !p.SBInMargin && innerW > 0 {
		mainGutter = ui.ScrollbarWidth
	}
	paneSBW := 0
	if nestingLevel > 0 {
		paneSBW = ui.ScrollbarWidth * nestingLevel
	}
	rowInnerW := max(0, innerW-mainGutter)
	paneGapW := 0
	if paneSBW > 0 {
		paneGapW = 1
	}

	return composeCtx{
		padW:      padW,
		rowInnerW: rowInnerW,
		paneSBW:   paneSBW,
		paneGapW:  paneGapW,
	}
}

// RowLayout describes the cells available to one row. Its bounds depend on
// the viewport and pane gutters, not the width of the text being painted.
type RowLayout struct {
	PadLeft, RowInnerW, ContentMax int
	GutterCols                     int // pane scrollbar followed by one blank separator column
}

func (ctx composeCtx) row(pane bool) RowLayout {
	gutter := 0
	if pane && ctx.paneSBW > 0 {
		gutter = min(ctx.rowInnerW, ctx.paneSBW+ctx.paneGapW)
	}
	return RowLayout{PadLeft: ctx.padW, RowInnerW: ctx.rowInnerW, ContentMax: ctx.rowInnerW - gutter, GutterCols: gutter}
}

// ComposeRow builds one full-width composed chat row. Compose reserves nested
// gutter columns as spaces only; shellchat paints native gutter cells after
// content in the RowPainter.
func ComposeRow(p ComposeParams, vpRow int, globalLine int, rawLine string, paneInfo chatprojection.PaneLineInfo) string {
	if rawLine == "" && p.InnerW < 1 {
		return ""
	}
	ctx := buildComposeCtx(p)
	return composeOneRow(ctx, rawLine, paneInfo.PaneID != "")
}

func composeOneRow(ctx composeCtx, line string, paneRow bool) string {
	trimmed := rendering.TrimRightAnsiSpaces(line)
	visW := rendering.VisibleWidth(trimmed)
	geometry := ctx.row(paneRow)
	if visW > geometry.ContentMax {
		if geometry.ContentMax == 0 {
			trimmed = ""
		} else {
			trimmed = rendering.TruncateLine(trimmed, geometry.ContentMax)
		}
		visW = rendering.VisibleWidth(trimmed)
	}

	// The gutter reserve is spaces only; native paint fills the final gutter
	// cell. At narrow widths it shrinks with the row instead of overflowing.
	pad := strings.Repeat(" ", ctx.padW)
	return pad + trimmed + strings.Repeat(" ", max(0, geometry.ContentMax-visW)+geometry.GutterCols) + pad
}

// Compose builds full-width chat row geometry with scrollbar gutters.
// Backgrounds are native PaintLine metadata, not composed text. Tests consume
// these rows; production uses
// message-level VirtItems via Screen.SetMessages and PaintLineAt at paint time.
func Compose(p ComposeParams) []string {
	if len(p.RawLines) == 0 {
		return nil
	}
	ctx := buildComposeCtx(p)
	out := make([]string, len(p.RawLines))
	for i, line := range p.RawLines {
		out[i] = composeOneRow(ctx, line, i < len(p.PaneLineMap) && p.PaneLineMap[i].PaneID != "")
	}
	return out
}

// NestedGutterX returns the list-local X of the nested pane scrollbar. The
// column after it is a blank separator before the main chat scrollbar.
func NestedGutterX(p ComposeParams, listW int) int {
	ctx := buildComposeCtx(p)
	if ctx.paneSBW <= 0 || ctx.rowInnerW < ui.ScrollbarWidth || listW <= 0 {
		return -1
	}
	footprint := min(ctx.rowInnerW, ctx.paneSBW+ctx.paneGapW)
	x := ctx.padW + ctx.rowInnerW - footprint
	return min(x, listW-ui.ScrollbarWidth)
}
