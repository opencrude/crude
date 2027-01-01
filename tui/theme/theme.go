package theme

import (
	"image/color"

	"charm.land/lipgloss/v2"
)

// ShapeMode is a renderer capability, not a saved theme preference. The
// default needs only rectangular fills. No mode changes control geometry.
type ShapeMode uint8

// Shape modes identify how the renderer can draw curved UI elements.
const (
	SquareShapes ShapeMode = iota
	RasterCurves           // measured cells and an image protocol
	ShapeCells             // the renderer draws Crude's shape cells directly
)

type Theme struct {
	Name    string
	Colors  Colors
	Spacing Spacing
	Metrics Metrics
	Glyphs  Glyphs
	Type    Typography
	Styles  Styles
	Tree    Tree
	// Lines draws windows and panels with lines. Fills cannot separate them in
	// a terminal with few colors.
	Lines  bool
	Shapes ShapeMode
}

type Tree struct {
	Colors TreeColors
	Styles TreeStyles
	Config TreeConfig
}

type Colors struct {
	Bg, Fg, Muted, Accent, Accent2     color.Color
	StatusGit                          color.Color
	Success, Error, Warning, Border    color.Color
	Selection, SubPaneBg, IncompleteBg color.Color
	// Gutter is the editor gutter's explicit fill (line numbers, Git rail and
	// diagnostics), distinct from the text area so it reads as chrome on any
	// surface the editor is mounted on, including a window over other panes.
	Gutter color.Color
	// TextSelection is the distinct high-visibility fill for text ranges, not list rows.
	TextSelection, TextSelectionFg color.Color
	// ReviewCommentRange marks a range with an attached review comment.
	ReviewCommentRange color.Color
	// Hover is the background color for interactive elements (file tree
	// rows, tabs, command palette items, settings rows, etc.) when the
	// mouse cursor is over them but they aren't selected. Slightly dimmer
	// than Selection so the keyboard cursor still reads as the strongest
	// emphasis layer. Used uniformly across all hover-capable widgets so
	// the app feels like one coherent GUI rather than a collection of
	// panels that each have their own idea of what "hover" looks like.
	Hover color.Color
	// Shadow darkens what lies under a lifted element, such as the item that
	// follows the pointer during a drag.
	Shadow color.Color
	// Popup chrome colors. All popups (context menu, find/replace,
	// save dialog, text prompt, file picker, diagnostic) use a
	// unified design system; see widgets.PopupChromeConfig.
	// - PopupBg: the one fill of every window, menu, dialog and phone sheet. It
	//   is lighter than the page, which separates them without a border.
	// - PopupBorder: the border color when unfocused
	// - PopupBorderFocused: the border color when the popup has focus
	// - PopupTitle: title text color (unfocused)
	// - PopupTitleFocused: title text color (focused)
	// - PopupDivider: subtle separator line color
	// - PopupSubtleBg: hover/selection background for items in a list
	// - PopupButtonBg: filled button background (primary action)
	// - PopupButtonFg: filled button foreground
	PopupBg, PopupBorder, PopupBorderFocused, PopupTitle, PopupTitleFocused color.Color
	// FrameBg is the fill of the shell around its panels: the header, the
	// navigation rail, the footer and the gaps.
	PopupDivider, PopupSubtleBg, FrameBg color.Color
	PopupButtonBg, PopupButtonFg         color.Color
	Code                                 CodeColors
	Spinner                              SpinnerColors
	Diff                                 DiffColors
	Tree                                 TreeColors
}

type CodeColors struct {
	Keyword, String, Number, Comment     color.Color
	Function, Type, Operator, Bg, Border color.Color
	Property                             color.Color
}

type SpinnerColors struct {
	Grounding, Planning, Executing, Default, Done, Error color.Color
}

type DiffColors struct {
	File, Hunk, Context, Add, Delete color.Color
	// AddBg/DeleteBg tint the full row width behind additions/deletions so
	// diffs read as full-width colored bands instead of colored glyphs.
	AddBg, DeleteBg color.Color
}

type TreeColors struct {
	DirFg, FileFg, SymlinkFg color.Color
	SelectedBg, SelectedFg   color.Color
	CursorBg, CursorFg       color.Color
	// Hover is the background colour for the row under the mouse
	// cursor. Falls below SelectedBg and CursorBg in priority; see
	// filetree.render.formatLine for the ordering rules.
	Hover                                    color.Color
	IndentLine                               color.Color
	GitModified, GitAdded, GitDeleted        color.Color
	GitUntracked, GitConflicted              color.Color
	IconDir, IconFile, IconSymlink, BorderFg color.Color
	DiagError, DiagWarning, DiagInfo         color.Color
}

type TreeStyles struct {
	DirStyle, FileStyle                lipgloss.Style
	SelectedStyle, CursorStyle         lipgloss.Style
	GitModifiedStyle, GitAddedStyle    lipgloss.Style
	GitDeletedStyle, GitUntrackedStyle lipgloss.Style
}

type TreeConfig struct {
	ShowIcons       bool
	ShowGitStatus   bool
	ShowDiagnostics bool
	ShowHidden      bool
	DefaultWidth    int
	MinWidth        int
	MaxWidth        int
	UseNerdFont     *bool // nil = auto-detect
	// UseCrudeFont selects the symbols that Crude RTL draws, such as the logos
	// of the agents; nil = auto-detect.
	UseCrudeFont *bool
}

// Insets is a four-sided padding in cells. Declared in theme (not ui) because
// theme cannot import ui (ui imports theme); ui aliases this type as ui.Insets
// so component code keeps its existing spelling.
type Insets struct {
	Top, Right, Bottom, Left int
}

type Spacing struct {
	PadLR        int
	FieldGap     int
	ButtonGap    int
	DialogPad    int
	FormIndent   int
	LabelColGap  int
	FormTitlePad int
	// Frame is the blank inset around the WHOLE shell, outside every piece
	// of chrome (header, status bar, activity rail, tab bar, content). It is
	// the runtime form of the user-configurable shell frame paddings in
	// Settings → Appearance; the viewmodel folds it into the shell geometry
	// instead of hardcoding the legacy one-row top inset.
	Frame Insets
	// Gutter is the blank at the right that the terminal itself keeps, for
	// its scrollbar. The shell gives that much less there, so that both sides
	// of the window look alike.
	Gutter int
}

type WindowStyles struct {
	Border          lipgloss.Style
	Title           lipgloss.Style
	TitleFocused    lipgloss.Style
	TitleBg         lipgloss.Style
	TitleBgFocused  lipgloss.Style
	BodyBg          lipgloss.Style
	CloseBtn        lipgloss.Style
	CloseBtnFocused lipgloss.Style
	BorderFocused   lipgloss.Style
}

type Styles struct {
	Header, Separator, DimLabel, AccentLabel            lipgloss.Style
	Body, Button, ButtonFocus, ButtonDim, DialogBg      lipgloss.Style
	CodeBlock, ToolActive, ToolDone, ToolError          lipgloss.Style
	ThinkingLine, UserLabel, AsstLabel, IncompleteLabel lipgloss.Style
	ErrorText, StatusBar, InputPrompt, InputText        lipgloss.Style
	Highlight, DangerText, RetryText, AwaitText         lipgloss.Style
	Window                                              WindowStyles
}

func named(name string, th *Theme) *Theme {
	th.Name = name
	return th
}
