package ui

import (
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// IconButton uses native Button activation, focus and hover for compact chrome.
// The accessible label is also the shell-owned tooltip.
type IconButton struct {
	*Button
	glyph, name string
	tokens      *TokenSet
	tabAction   bool
	inline      bool
	large       bool // a phone draws the glyph at the phone icon size
}

// phoneIconTarget is the width of a bare icon in a phone's strip.
const phoneIconTarget = 5

// Layout places the button in r.
func (b *IconButton) Layout(ctx LayoutContext, r Rect) {
	b.large = ctx.Phone() && !b.inline
	b.Button.Layout(ctx, r)
}

func NewIconButton(id ComponentID, glyph, name, action string, tokens *TokenSet) *IconButton {
	b := &IconButton{Button: NewButton(id, name, action), glyph: glyph, name: name}
	b.SetTokens(tokens)
	return b
}

// NewTabButton is the content-adjacent plus used by every tab-strip host.
func NewTabButton(id ComponentID, name, action string, tokens *TokenSet) *IconButton {
	b := NewIconButton(id, "+", name, action, tokens)
	b.tabAction = true
	return b
}

// SetInline aligns the glyph with the content edge and includes only the
// trailing gap in its hit target. The adjacent title starts at the next cell.
func (b *IconButton) SetInline(inline bool) { b.inline = inline }

// SetGlyph updates the visible mark without replacing the button or its accessible name.
func (b *IconButton) SetGlyph(glyph string) { b.glyph = glyph }

// SetName updates the tooltip and the accessible name.
func (b *IconButton) SetName(name string) { b.name, b.label = name, name }

func (b *IconButton) SetTokens(tokens *TokenSet) {
	b.tokens = tokens
	b.Button.SetTokens(tokens)
}

// Measure reports the glyph with a column of space on each side.
func (b *IconButton) Measure(ctx LayoutContext, cs Constraints) Size {
	width := rendering.VisibleWidth(b.glyph) + 2
	if ctx.Phone() && !b.inline {
		width = phoneIconTarget
	} else if b.inline {
		width--
	} else if b.tabAction {
		width = 5
	}
	return cs.ClampSize(Size{W: width, H: 1})
}

func (b *IconButton) Paint(buf *surface.CellBuffer, ox, oy int, ctx PaintContext) {
	r := b.Bounds()
	if r.Empty() || b.tokens == nil {
		return
	}
	fg, bg, attr := b.tokens.Color(ColorMuted), b.tokens.Color(ColorBg), cell.Attrs(0)
	if b.tabAction && !b.inline {
		attr = cell.AttrBold
	}
	switch ResolveControlState(b.disabled, ctx.Focused, b.selected, false, ctx.Hovered) {
	case StateDisabled:
		fg = b.tokens.Color(ColorMuted)
	case StateFocused:
		fg, bg = b.tokens.Color(ColorFg), b.tokens.TreeCursorBg()
		if !b.tokens.Chips() {
			attr = cell.AttrUnderline
		}
	case StateSelected:
		fg, bg = b.tokens.Color(ColorFg), b.tokens.Color(ColorSelection)
	case StateHovered:
		bg = b.tokens.Color(ColorHover)
		fg = b.tokens.Color(ColorFg)
		if b.variantSet && b.variant == VariantDanger {
			fg = b.tokens.Color(ColorError)
		}
	}
	page := b.tokens.Color(ColorBg)
	FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	if b.tokens.Chips() && r.W > 2 && !b.inline && !bg.Equal(page) {
		paintRound(buf, ox+r.X, oy+r.Y, r.W, bg, page, b.tokens)
	}
	if glyph := b.phoneGlyph(); b.large && r.W >= LargeIconCols && IsLargeIcon(glyph) {
		PaintTextIcon(buf, ox+r.X+(r.W-LargeIconCols)/2, oy+r.Y, glyph, fg, bg)
		return
	}
	width := rendering.VisibleWidth(b.glyph)
	if r.W >= width {
		inset := (r.W - width) / 2
		if b.inline {
			inset = 0
		}
		buf.WriteString(ox+r.X+inset, oy+r.Y, b.glyph, fg, bg, attr)
	}
}

// phoneGlyph is the glyph as an icon: a tab strip's plus sign is a letter in a
// terminal, too small beside a phone's icons.
func (b *IconButton) phoneGlyph() string {
	if b.tabAction && b.tokens.NerdFont() {
		return AddIcon.Nerd
	}
	return b.glyph
}

// Tooltip names the button (TooltipSource).
func (b *IconButton) Tooltip() (string, Rect, bool) {
	return b.name, Rect{W: b.Bounds().W, H: b.Bounds().H}, !b.Bounds().Empty()
}

// Attention marks stay distinguishable without color or a special font.
var (
	// NewFolderIcon identifies folder creation in tree and picker controls.
	NewFolderIcon = ActionIcon{Text: "+", Nerd: "\ueec7"}
	// TerminalIcon names the terminal destination in the footer and palette.
	TerminalIcon = ActionIcon{Text: "$", Nerd: "\uf120"}
	// PerformanceIcon names the performance dashboard.
	PerformanceIcon = ActionIcon{Text: "p", Nerd: "\uf21e"}
	// ProblemsIcon names the panel. Individual diagnostic counts keep their severity icons.
	ProblemsIcon = ActionIcon{Text: "E", Nerd: "\uf071"}
	// TrashIcon removes something for good; BroomIcon tidies up what is old.
	TrashIcon = ActionIcon{Text: "x", Nerd: "\uf1f8"}
	BroomIcon = ActionIcon{Text: "~", Nerd: "\U000f00e2"}
	// MenuIcon opens the navigation; MoreIcon opens the other commands of
	// what it stands beside.
	MenuIcon = ActionIcon{Text: "☰", Nerd: "\uf0c9"}
	MoreIcon = ActionIcon{Text: "⋮", Nerd: "\uf142"}
	// AddIcon adds a resource to a collection.
	AddIcon = ActionIcon{Text: "+", Nerd: "\uf067"}
	// MinimizedIcon marks an agent whose tab is minimized
	// (nf-fa-window_minimize).
	MinimizedIcon = ActionIcon{Text: "-", Nerd: "\uf2d1"}
	// IncognitoIcon identifies a private session (nf-fa-mask).
	IncognitoIcon = ActionIcon{Text: "Incognito ·", Nerd: "\uef07"}
	// DrivenIcon identifies an agent that an outside app drives over MCP
	// (nf-fa-plug).
	DrivenIcon = ActionIcon{Text: "MCP ·", Nerd: "\uf1e6"}
	// SuccessIcon marks a completed item in a status column.
	SuccessIcon = ActionIcon{Text: "+", Nerd: "\ueab2"}
	// CheckIcon marks a selected or answered item.
	CheckIcon = ActionIcon{Text: "*", Nerd: "\ueab2"}
	// PinIcon offers to pin an item (nf-md-pin_outline).
	PinIcon = ActionIcon{Text: "Pin", Nerd: "\U000f0931"}
	// PinnedIcon identifies an explicit pin and offers to release it (nf-md-pin).
	PinnedIcon = ActionIcon{Text: "Unpin", Nerd: "\U000f0403"}
	// EditIcon identifies changes or an editable revision.
	EditIcon = ActionIcon{Text: "*", Nerd: "\uf040"}
	// InfoIcon marks information without a surrounding circle (nf-fa-info).
	InfoIcon = ActionIcon{Nerd: "\uf129"}
	// WarningIcon marks a warning that needs attention.
	WarningIcon = ActionIcon{Text: "!", Nerd: "\uf071"}
	// ErrorIcon marks a failed operation.
	ErrorIcon = ActionIcon{Text: "x", Nerd: "\uf00d"}
	// BugIcon marks Report a bug (nf-fa-bug); plain text needs no mark.
	BugIcon = ActionIcon{Nerd: "\uf188"}
)

// Menu icons. A menu gives them to the rows that people look for most; the
// other rows keep the same column empty, and plain text has no column.
var (
	// CopyIcon, CutIcon and PasteIcon are one set (nf-md-content_copy,
	// nf-md-content_cut, nf-md-content_paste).
	CopyIcon  = ActionIcon{Nerd: "\U000f018f"}
	CutIcon   = ActionIcon{Nerd: "\U000f0190"}
	PasteIcon = ActionIcon{Nerd: "\U000f0192"}
	// FindIcon is the glyph of the search fields (nf-fa-search).
	FindIcon = ActionIcon{Nerd: "\uf002"}
	// LightbulbIcon offers fixes for the code at the caret (nf-cod-lightbulb).
	LightbulbIcon = ActionIcon{Nerd: "\uea61"}
	// AskIcon asks Crude about something (nf-fa-comment).
	AskIcon = ActionIcon{Nerd: "\uf075"}
	// HistoryIcon opens earlier versions (nf-fa-history).
	HistoryIcon = ActionIcon{Nerd: "\uf1da"}
	// CommitIcon is one commit, CompareIcon two versions side by side
	// (nf-cod-git_commit, nf-cod-git_compare).
	CommitIcon  = ActionIcon{Nerd: "\ueafc"}
	CompareIcon = ActionIcon{Nerd: "\ueafd"}
	// DiscardIcon puts the committed text back (nf-fa-undo).
	DiscardIcon = ActionIcon{Nerd: "\uf0e2"}
	// PushIcon, PullIcon and FetchIcon move commits (nf-fa-upload,
	// nf-fa-download, nf-fa-cloud_arrow_down).
	PushIcon  = ActionIcon{Nerd: "\uf093"}
	PullIcon  = ActionIcon{Nerd: "\uf019"}
	FetchIcon = ActionIcon{Nerd: "\uf0ed"}
	// BranchIcon is the branch of every Git view (nf-oct-git_branch).
	BranchIcon = ActionIcon{Nerd: "\uf418"}
	// StashIcon puts changes away (nf-fa-box_archive).
	StashIcon = ActionIcon{Nerd: "\uf187"}
	// StarIcon marks a favorite (nf-cod-star_full), MergeIcon a merge
	// (nf-cod-git_merge), and WebIcon a page of a server (nf-fa-globe).
	StarIcon  = ActionIcon{Text: "*", Nerd: "\ueb59"}
	MergeIcon = ActionIcon{Nerd: "\ueafe"}
	WebIcon   = ActionIcon{Nerd: "\uf0ac"}
	// UnfoldIcon opens every folder or file of a list, and FoldIcon closes
	// them (nf-md-unfold_more_horizontal, nf-md-unfold_less_horizontal).
	UnfoldIcon = ActionIcon{Text: "Expand all", Nerd: "\U000f054f"}
	FoldIcon   = ActionIcon{Text: "Collapse all", Nerd: "\U000f054e"}
	// StageIcon puts a change in the next commit and UnstageIcon takes it out
	// (nf-fa-plus, nf-fa-minus).
	StageIcon   = ActionIcon{Nerd: "\uf067"}
	UnstageIcon = ActionIcon{Nerd: "\uf068"}
	// WriteIcon asks a model to write a text (nf-md-creation).
	WriteIcon = ActionIcon{Nerd: "\U000f0674"}
	// StopIcon ends what runs (nf-fa-stop).
	StopIcon = ActionIcon{Nerd: "\uf04d"}
	// TagIcon is a tag, and CloudIcon something on a server (nf-fa-tag,
	// nf-fa-cloud).
	TagIcon   = ActionIcon{Nerd: "\uf02b"}
	CloudIcon = ActionIcon{Nerd: "\uf0c2"}
	// FolderIcon is a folder on the disk (nf-fa-folder).
	FolderIcon = ActionIcon{Nerd: "\uf07b"}
	// HideIcon takes something off the screen (nf-fa-eye_slash).
	HideIcon = ActionIcon{Nerd: "\uf070"}
	// PersonIcon shows who wrote something (nf-fa-user).
	PersonIcon = ActionIcon{Nerd: "\uf007"}
)
