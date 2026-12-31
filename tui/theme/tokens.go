package theme

// Glyphs are the shared terminal glyph tokens used by chrome and controls.
// Themes may override them; the factory supplies defaults so product code
// never hard-codes box/prompt/close glyphs when tokens are available.
type Glyphs struct {
	Prompt         string // unused; must stay empty. Never paint ❯.
	Search         string
	Replace        string
	Close          string
	Errand         string // workspace assistant
	ErrandWorking  string // alternate shape on the shared activity clock
	CornerTL       string
	CornerTR       string
	CornerBL       string
	CornerBR       string
	BorderH        string
	BorderV        string
	ScrollbarTrack string
	TreeExpanded   string
	TreeCollapsed  string
	// FoldExpanded and FoldCollapsed mark editor fold headers in the gutter.
	// They are chevrons, as in VS Code, not tree triangles.
	FoldExpanded  string
	FoldCollapsed string
	// AccordionClosed and AccordionOpen end an accordion header or an
	// expandable list row: down while closed, up while open.
	AccordionClosed  string
	AccordionOpen    string
	WrapContinuation string
	BreadcrumbSep    string
	SwitchOn         string // filled marker of an enabled switch control
	SwitchOff        string // hollow marker of a disabled switch control
	CycleLeft        string // previous-value affordance of a cycle control
	CycleRight       string // next-value affordance of a cycle control
	Modified         string // unsaved-change marker (rail, footer, field labels)
	FocusEdge        string // left edge marking the focused form row or selected card
	// ProgressBar fills a measured progress bar cell by cell; ProgressHalf
	// fills its last half cell. The unfilled track uses ProgressBar in a
	// quiet color.
	ProgressBar  string
	ProgressHalf string
}

// Typography captures semantic text emphasis that themes may vary without
// changing control structure. Terminal UIs primarily express this via bold /
// italic flags rather than font families.
type Typography struct {
	TitleBold       bool
	LabelBold       bool
	MutedItalic     bool
	PromptBold      bool
	CodeBlockItalic bool
}

// Metrics are layout-affecting control measurements. Changing these must
// invalidate layout; color-only theme changes must not.
type Metrics struct {
	TitleBarHeight  int
	BorderWidth     int
	ScrollbarWidth  int
	MinDialogWidth  int
	MinDialogHeight int
	ButtonPadX      int
	InputMinWidth   int
}

// DefaultGlyphs returns the shared reference glyph table.
func DefaultGlyphs() Glyphs {
	return Glyphs{
		Prompt:           "",
		Search:           "\uf002",
		Replace:          "\ueb3d",
		Close:            "x",
		Errand:           "✦",
		ErrandWorking:    "✧",
		CornerTL:         "╭",
		CornerTR:         "╮",
		CornerBL:         "╰",
		CornerBR:         "╯",
		BorderH:          "─",
		BorderV:          "│",
		ScrollbarTrack:   "│",
		TreeExpanded:     "▾",
		TreeCollapsed:    "▸",
		FoldExpanded:     "⌄",
		FoldCollapsed:    "›",
		AccordionClosed:  "▾",
		AccordionOpen:    "▴",
		WrapContinuation: "↩",
		BreadcrumbSep:    "›",
		SwitchOn:         "●",
		SwitchOff:        "○",
		CycleLeft:        "‹",
		CycleRight:       "›",
		Modified:         "●",
		FocusEdge:        "▎",
		ProgressBar:      "━",
		ProgressHalf:     "╸",
	}
}

// Chevrons of the VS Code codicon set, as Nerd Fonts map them
// (nf-cod-chevron_down U+EAB4, nf-cod-chevron_right U+EAB6,
// nf-cod-chevron_up U+EAB7).
const (
	nerdFoldExpanded  = "\ueab4"
	nerdFoldCollapsed = "\ueab6"
	nerdChevronUp     = "\ueab7"
)

// WithFontGlyphs returns g with the glyphs that depend on the terminal font.
// Nerd Fonts use codicon close, fold and accordion controls.
func WithFontGlyphs(g Glyphs, nerdFont bool) Glyphs {
	def := DefaultGlyphs()
	g.Close, g.Errand, g.ErrandWorking = def.Close, def.Errand, def.ErrandWorking
	g.FoldExpanded, g.FoldCollapsed = def.FoldExpanded, def.FoldCollapsed
	g.AccordionClosed, g.AccordionOpen = def.AccordionClosed, def.AccordionOpen
	if nerdFont {
		g.Close = "\uea76"
		// nf-fa-droplet and nf-md-water_outline: the drop of Crude, full and
		// empty. Crude's own font draws the drop itself (TokenSet.ErrandMark).
		g.Errand, g.ErrandWorking = "\uf043", "\U000f0e0a"
		g.FoldExpanded, g.FoldCollapsed = nerdFoldExpanded, nerdFoldCollapsed
		g.AccordionClosed, g.AccordionOpen = nerdFoldExpanded, nerdChevronUp
	}
	// A tree opens with the same chevrons, unless its theme has marks of its own.
	shared := func(mark *string, plain, nerd string) {
		if *mark == plain || *mark == nerd {
			*mark = plain
			if nerdFont {
				*mark = nerd
			}
		}
	}
	shared(&g.TreeExpanded, def.TreeExpanded, nerdFoldExpanded)
	shared(&g.TreeCollapsed, def.TreeCollapsed, nerdFoldCollapsed)
	return g
}

// DefaultTypography returns the shared reference typography table.
func DefaultTypography() Typography {
	return Typography{
		TitleBold:       true,
		LabelBold:       false,
		MutedItalic:     true,
		PromptBold:      false,
		CodeBlockItalic: false,
	}
}

// DefaultMetrics returns the shared reference metric table.
func DefaultMetrics() Metrics {
	return Metrics{
		TitleBarHeight:  1,
		BorderWidth:     1,
		ScrollbarWidth:  1,
		MinDialogWidth:  32,
		MinDialogHeight: 8,
		ButtonPadX:      2,
		InputMinWidth:   10,
	}
}
