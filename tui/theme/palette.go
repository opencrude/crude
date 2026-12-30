package theme

import (
	"fmt"
	"math"

	"charm.land/lipgloss/v2"
)

// palette is a theme in the few colors that a designer chooses. The roles of
// Colors come from it, so one color means the same everywhere: accent marks
// what is active, accent2 what can be opened, and surfaces stay almost neutral
// so that only text and signals carry color.
type palette struct {
	bg, fg, muted string
	quiet         string // facts that matter less than muted ones
	// accent marks the active thing, accent2 links and buttons.
	accent, accent2, git      string
	success, failure, warning string

	border, popupBorder, shadow string
	// Surfaces around and above the page: the frame of the shell, windows,
	// cards in a page, the editor gutter, fields, and what is under the pointer.
	frame, raised, pane, gutter, fill, hover string
	// The current row, the row with the keyboard, and marked text.
	selection, cursor, textSelection, textSelectionFg string
	buttonBg, buttonFg                                string
	errorBg, noteBg, addBg, deleteBg                  string

	keyword, text, number, comment                 string
	function, typeName, operator, property, folder string
}

// pictureColor is the color nearest to hex that a Sixel picture can also show.
// Sixel has a hundred steps for each part of a color, so a picture that
// continues a surface, as the round corner of a window does, would else be one
// shade off. An eye sees a tint in a gray much sooner than a step of light, so
// the parts keep their distance to one another.
func pictureColor(hex string) string {
	r, g, b, _ := lipgloss.Color(hex).RGBA()
	want := [3]int{int(r >> 8), int(g >> 8), int(b >> 8)}
	level := func(percent int) int { return (percent*255 + 50) / 100 }
	square := func(v int) int { return v * v }
	best, cost := want, math.MaxInt
	for i := range 27 {
		var c [3]int
		for part, move := range [3]int{i%3 - 1, i/3%3 - 1, i/9 - 1} {
			c[part] = level(min(max((want[part]*100+127)/255+move, 0), 100))
		}
		light := c[0] + c[1] + c[2] - want[0] - want[1] - want[2]
		tint := square(c[1]-c[0]-want[1]+want[0]) + square(c[2]-c[1]-want[2]+want[1])
		if now := 54*tint + square(light); now < cost {
			best, cost = c, now
		}
	}
	return fmt.Sprintf("#%02x%02x%02x", best[0], best[1], best[2])
}

func (p palette) colors() Colors {
	c := lipgloss.Color
	for _, surface := range []*string{&p.bg, &p.frame, &p.raised, &p.border, &p.popupBorder} {
		*surface = pictureColor(*surface)
	}
	return Colors{
		Bg: c(p.bg), Fg: c(p.fg), Muted: c(p.muted), Accent: c(p.accent), Accent2: c(p.accent2),
		StatusGit: c(p.git), Success: c(p.success), Error: c(p.failure), Warning: c(p.warning), Border: c(p.border),
		Selection: c(p.selection), SubPaneBg: c(p.pane), IncompleteBg: c(p.errorBg), Gutter: c(p.gutter),
		TextSelection: c(p.textSelection), TextSelectionFg: c(p.textSelectionFg), ReviewCommentRange: c(p.noteBg),
		Hover: c(p.hover), Shadow: c(p.shadow),
		PopupBg: c(p.raised), FrameBg: c(p.frame), PopupBorder: c(p.popupBorder), PopupBorderFocused: c(p.accent2),
		PopupTitle: c(p.muted), PopupTitleFocused: c(p.accent2), PopupDivider: c(p.border), PopupSubtleBg: c(p.fill),
		PopupButtonBg: c(p.buttonBg), PopupButtonFg: c(p.buttonFg),
		Code: CodeColors{
			Keyword: c(p.keyword), String: c(p.text), Number: c(p.number), Comment: c(p.comment),
			Function: c(p.function), Type: c(p.typeName), Operator: c(p.operator), Property: c(p.property),
			Bg: c(p.raised), Border: c(p.border),
		},
		Spinner: SpinnerColors{
			Grounding: c(p.accent), Planning: c(p.accent2), Executing: c(p.success),
			Default: c(p.muted), Done: c(p.success), Error: c(p.failure),
		},
		Diff: DiffColors{
			File: c(p.muted), Hunk: c(p.quiet), Context: c(p.muted),
			Add: c(p.success), Delete: c(p.failure), AddBg: c(p.addBg), DeleteBg: c(p.deleteBg),
		},
		Tree: TreeColors{
			DirFg: c(p.fg), FileFg: c(p.fg), SymlinkFg: c(p.muted),
			SelectedBg: c(p.selection), SelectedFg: c(p.fg), CursorBg: c(p.cursor), CursorFg: c(p.fg),
			Hover: c(p.hover), IndentLine: c(p.border), BorderFg: c(p.border),
			GitModified: c(p.warning), GitAdded: c(p.success), GitDeleted: c(p.failure),
			GitUntracked: c(p.quiet), GitConflicted: c(p.failure),
			IconDir: c(p.folder), IconFile: c(p.muted), IconSymlink: c(p.accent2),
			DiagError: c(p.failure), DiagWarning: c(p.warning), DiagInfo: c(p.accent2),
		},
	}
}
