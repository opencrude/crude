package ui

import (
	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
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
	finger      bool // laid out for touch, which leaves no focus or hover behind
}

// phoneIconTarget is the width of a bare icon in a phone's strip.
const phoneIconTarget = 5

// Layout places the button in r.
func (b *IconButton) Layout(ctx LayoutContext, r Rect) {
	b.large, b.finger = ctx.Phone() && !b.inline, ctx.Touch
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
	switch ResolveControlState(b.disabled, ctx.Focused && !b.finger, b.selected, false, ctx.Hovered && !b.finger) {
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
		PaintDrop(buf, Rect{X: ox + r.X, Y: oy + r.Y, W: r.W, H: 1}, bg, page, b.tokens)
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
		buf.WriteString(ox+r.X+inset, oy+r.Y+(r.H-1)/2, b.glyph, fg, bg, attr)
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

// Destinations and actions keep their glyph when they move from a menu to a
// rail or page. The caller supplies any command-specific plain text.
var (
	// AgentIcon represents an agent or a new chat.
	AgentIcon = ActionIcon{Nerd: "\U000f06a9"}
	// ErrandIcon uses the idle star of the workspace assistant.
	ErrandIcon = ActionIcon{Nerd: theme.WithFontGlyphs(theme.DefaultGlyphs(), true).Errand}
	// SkillsIcon opens the skills of a session or the skills catalog.
	SkillsIcon = ActionIcon{Nerd: "\uf0d0"}
	// ConnectIcon connects to a service, such as a notebook kernel.
	ConnectIcon = ActionIcon{Nerd: "\uf1e6"}
	// MCPIcon identifies an MCP connection.
	MCPIcon = ConnectIcon
	// MemoryIcon marks saved memories.
	MemoryIcon = ActionIcon{Nerd: "\uf02d"}
	// DatabaseIcon represents the workspace index and data sources.
	DatabaseIcon = ActionIcon{Nerd: "\uf1c0"}
	// JobsIcon opens background jobs.
	JobsIcon = ActionIcon{Nerd: "\uf0ae"}
	// PlanIcon marks the agent's plan.
	PlanIcon = ActionIcon{Nerd: "\U000f014e"}
	// ReasoningIcon marks a thought or the model's reasoning effort.
	ReasoningIcon = ActionIcon{Nerd: "\U000f09d1"}
	// CheckCircleIcon marks a decision or a successful check.
	CheckCircleIcon = ActionIcon{Nerd: "\uf058"}
	// DetailsIcon opens the details of the current view.
	DetailsIcon = ActionIcon{Text: "I", Nerd: "\uf05a"}
	// WorkspaceIcon opens the workspace panel.
	WorkspaceIcon = ActionIcon{Nerd: "\uf0b1"}
	// MessagesIcon identifies messages in a conversation.
	MessagesIcon = ActionIcon{Nerd: "\U000f0369"}
	// FileIcon marks a generic file, a new file or a page.
	FileIcon = ActionIcon{Nerd: "\uf15b"}
	// ImageIcon, AudioIcon and VideoIcon are kinds of media.
	ImageIcon = ActionIcon{Nerd: "\uf03e"}
	AudioIcon = ActionIcon{Nerd: "\uf001"}
	VideoIcon = ActionIcon{Nerd: "\uf03d"}
	// CompactIcon makes a long thing short (nf-cod-fold).
	CompactIcon = ActionIcon{Nerd: "\ueaf5"}
	// OpenFileIcon opens or reads a file.
	OpenFileIcon = ActionIcon{Nerd: "\uf15c"}
	// DuplicateIcon makes a second copy beside the first.
	DuplicateIcon = ActionIcon{Nerd: "\U000f0191"}
	// AttachIcon adds a file to a message.
	AttachIcon = ActionIcon{Text: "+", Nerd: "\uf0c6"}
	// SpeakIcon reads text aloud.
	SpeakIcon = ActionIcon{Nerd: "\uf028"}
	// SplitIcon puts two views side by side.
	SplitIcon = ActionIcon{Text: "Split", Nerd: "\uf0db"}
	// PanelIcon puts a view into the bottom panel.
	PanelIcon = ActionIcon{Nerd: "\U000f10a9"}
	// ShowIcon shows what HideIcon hides.
	ShowIcon = ActionIcon{Nerd: "\uf06e"}
	// QuietIcon stops what goes on by itself (nf-fa-moon).
	QuietIcon = ActionIcon{Nerd: "\uf186"}
	// RefreshIcon reads the current state again.
	RefreshIcon = ActionIcon{Text: "Refresh", Nerd: "\uf021"}
	// SettingsIcon opens settings.
	SettingsIcon = ActionIcon{Nerd: "\uf013"}
	// ShieldIcon marks administrator rights.
	ShieldIcon = ActionIcon{Nerd: "\uf132"}
	// OpenFolderIcon marks a folder that is open.
	OpenFolderIcon = ActionIcon{Nerd: fileicons.OpenFolder}
)

// Attention marks stay distinguishable without color or a special font.
var (
	// NewFolderIcon identifies folder creation in tree and picker controls.
	NewFolderIcon = ActionIcon{Text: "+", Nerd: "\ueec7"}
	// TerminalIcon is a terminal. The filled window leaves the same gap before a
	// word as the other icons; a bare prompt touches it.
	TerminalIcon = ActionIcon{Text: "$", Nerd: "\U000f018d"}
	// PerformanceIcon names the performance dashboard.
	PerformanceIcon = ActionIcon{Text: "p", Nerd: "\uf21e"}
	// ProblemsIcon names the panel. Individual diagnostic counts keep their severity icons.
	ProblemsIcon = ActionIcon{Text: "E", Nerd: "\uf071"}
	// TrashIcon removes something for good; BroomIcon tidies up what is old.
	TrashIcon = ActionIcon{Text: "x", Nerd: "\uf1f8"}
	BroomIcon = ActionIcon{Text: "~", Nerd: "\U000f00e2"}
	// MenuIcon opens the navigation; MoreIcon opens the other commands of
	// what it stands beside.
	MenuIcon = ActionIcon{Text: "≡", Nerd: "\uf0c9"}
	MoreIcon = ActionIcon{Text: "⋮", Nerd: "\uf142"}
	// AddIcon adds a resource to a collection.
	AddIcon = ActionIcon{Text: "+", Nerd: "\uf067"}
	// CherryIcon takes one commit to another branch, SaveIcon writes a file.
	CherryIcon = ActionIcon{Nerd: "\ue29b"}
	SaveIcon   = ActionIcon{Nerd: "\uf0c7"}
	// WindowIcon opens something in a window of its own, RunIcon starts or
	// continues work, and PowerIcon ends an agent.
	WindowIcon = ActionIcon{Nerd: "\uf2d2"}
	RunIcon    = ActionIcon{Nerd: "\uf04b"}
	PowerIcon  = ActionIcon{Nerd: "\uf011"}
	// MinimizedIcon marks an agent whose tab is minimized
	// (nf-fa-window_minimize).
	MinimizedIcon = ActionIcon{Text: "-", Nerd: "\uf2d1"}
	// IncognitoIcon identifies a private session (nf-fa-mask).
	IncognitoIcon = ActionIcon{Text: "Incognito ·", Nerd: "\uef07"}
	// OutsideIcon marks a chat that began in another program, where no logo can
	// say it (nf-fa-external_link).
	OutsideIcon = ActionIcon{Nerd: "\uf08e"}
	// DrivenIcon identifies an agent that an outside app drives over MCP
	// (nf-fa-plug).
	DrivenIcon = ActionIcon{Text: "MCP ·", Nerd: MCPIcon.Nerd}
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
	// QuestionIcon is a question of an agent (nf-fa-question_circle).
	QuestionIcon = ActionIcon{Text: "?", Nerd: "\uf059"}
	// LightbulbIcon marks a suggestion, hint or code action (nf-md-lightbulb).
	LightbulbIcon = ActionIcon{Nerd: "\U000f0335"}
	// AskIcon asks Crude about something (nf-fa-comment).
	AskIcon = ActionIcon{Nerd: "\uf075"}
	// HistoryIcon opens earlier versions (nf-fa-history).
	HistoryIcon = ActionIcon{Nerd: "\uf1da"}
	// The commands of the editor menu: text cursor, replace, go to a place, a
	// line number, code, rename, format and comment.
	SelectionIcon = ActionIcon{Nerd: "\U000f05e7"}
	// SelectRowIcon checks one row of a list and SelectRowsIcon all of them
	// (nf-md-checkbox_marked, nf-md-checkbox_multiple_marked).
	SelectRowIcon  = ActionIcon{Nerd: "\U000f0132"}
	SelectRowsIcon = ActionIcon{Nerd: "\U000f0139"}
	ReplaceIcon    = ActionIcon{Nerd: "\ueb3d"}
	StorageIcon    = ActionIcon{Nerd: "\uf0a0"}
	UsageIcon      = ActionIcon{Nerd: "\uf200"}
	GoToIcon       = ActionIcon{Nerd: "\uf124"}
	LinesIcon      = ActionIcon{Nerd: "\uf0cb"}
	CodeIcon       = ActionIcon{Nerd: "\uf121"}
	RenameIcon     = ActionIcon{Nerd: "\U000f0455"}
	FormatIcon     = ActionIcon{Nerd: "\uf036"}
	CommentIcon    = ActionIcon{Nerd: "\U000f0fdf"}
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
	FolderIcon = ActionIcon{Nerd: fileicons.Folder}
	// HideIcon takes something off the screen (nf-fa-eye_slash).
	HideIcon = ActionIcon{Nerd: "\uf070"}
	// ComputerIcon is the computer that Crude runs on, ServerIcon another one,
	// and PhoneIcon a phone (nf-fa-desktop, nf-fa-server, nf-fa-mobile).
	ComputerIcon = ActionIcon{Nerd: "\uf108"}
	ServerIcon   = ActionIcon{Nerd: "\uf233"}
	PhoneIcon    = ActionIcon{Nerd: "\uf10b"}
	// PersonIcon shows who wrote something (nf-fa-user).
	PersonIcon = ActionIcon{Nerd: "\uf007"}
)
