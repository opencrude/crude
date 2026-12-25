package ui

import (
	"strings"
	"unicode/utf8"

	"crude/tui/cell"
	"crude/tui/theme"
)

// ConfirmPromptSeverity drives the icon, accent, and default button variant
// for confirm dialogs.
type ConfirmPromptSeverity int

const (
	ConfirmPromptInfo ConfirmPromptSeverity = iota
	ConfirmPromptWarning
	ConfirmPromptDanger
	ConfirmPromptQuestion
)

// Icon returns a font-aware attention mark. Text-only dialogs omit
// redundant decoration; warnings and destructive choices retain a sign.
func (s ConfirmPromptSeverity) Icon(nerd bool) string {
	switch s {
	case ConfirmPromptWarning:
		return WarningIcon.ForFont(nerd)
	case ConfirmPromptDanger:
		return ErrorIcon.ForFont(nerd)
	case ConfirmPromptQuestion:
		return ActionIcon{Nerd: "\ueb32"}.ForFont(nerd)
	default:
		return InfoIcon.ForFont(nerd)
	}
}

// actionVariant resolves a button's variant from its action semantics so the
// row reads like every ActionBar in the app: destructive actions are danger,
// the affirmative action is primary, neutral alternatives are secondary.
// Severity only disambiguates generic Yes (danger dialog → danger).
func actionVariant(actionID string, sev ConfirmPromptSeverity) ButtonVariant {
	switch actionID {
	case ConfirmActionSave, ConfirmActionOverwrite:
		return VariantPrimary
	case ConfirmActionDiscard:
		return VariantDanger
	case ConfirmActionYes:
		if sev == ConfirmPromptDanger {
			return VariantDanger
		}
		return VariantPrimary
	case ConfirmActionNo, ConfirmActionCancel:
		return VariantSecondary
	default:
		return VariantSecondary
	}
}

// Confirm button action IDs (WindowFrame path).
const (
	ConfirmActionYes     = "confirm.yes"
	ConfirmActionNo      = "confirm.no"
	ConfirmActionSave    = "confirm.save"
	ConfirmActionDiscard = "confirm.discard"
	ConfirmActionCancel  = "confirm.cancel"
	ConfirmActionAuto    = "confirm.auto"
	// ConfirmActionOverwrite writes the user's version over a changed file.
	ConfirmActionOverwrite = "confirm.overwrite"
	// ConfirmActionCompare opens a comparison instead of deciding.
	ConfirmActionCompare = "confirm.compare"
)

// ConfirmButtonSpec describes one action button in a confirm dialog. The
// variant is derived from ActionID semantics (destructive = danger,
// affirmative = primary, neutral = secondary).
type ConfirmButtonSpec struct {
	Label    string
	ActionID string
}

// ConfirmFrameSpec builds a WindowFrame-backed confirm dialog.
type ConfirmFrameSpec struct {
	Title        string
	Question     string
	Detail       string
	Severity     ConfirmPromptSeverity
	Buttons      []ConfirmButtonSpec
	FocusedIndex int
	Width        int
	// Option is a dialog-owned checkbox above the buttons, if present.
	Option *ToggleButton
	// DetailMaxLines caps wrapped detail lines; overflow collapses to a
	// "…" tail. 0 means no cap.
	DetailMaxLines int
	// DetailRows contains pre-wrapped literal rows, e.g. paths with repeated
	// spaces. When supplied it replaces the prose in Detail.
	DetailRows []string
	// Progress shows the measured transfer above the actions.
	Progress *ProgressBar
}

// ConfirmButtonID returns the component id for button index i.
func ConfirmButtonID(i int) ComponentID {
	return NewID(RootID, "confirm/btn-"+itoa(i))
}

// BuildConfirmFrame builds a unified WindowFrame dialog with question, detail,
// horizontal Button row, and hint. Buttons use the standard TokenSet +
// ButtonVariant pipeline shared with ActionBar, and the row sizes to its
// labels (no full-width accent slab).
func BuildConfirmFrame(th *theme.Theme, spec ConfirmFrameSpec) *ComponentWidget {
	if th == nil {
		th = theme.DefaultDark()
	}
	if spec.Width < 36 {
		spec.Width = 36
	}
	if spec.Width > 78 {
		spec.Width = 78
	}
	if len(spec.Buttons) == 0 {
		spec.Buttons = []ConfirmButtonSpec{
			{Label: "Yes", ActionID: ConfirmActionYes},
			{Label: "No", ActionID: ConfirmActionNo},
		}
	}
	if spec.FocusedIndex < 0 || spec.FocusedIndex >= len(spec.Buttons) {
		spec.FocusedIndex = len(spec.Buttons) - 1
	}

	// Every color is a role: the frame fills the dialog and the host's
	// tokens resolve the text, so a theme switch recolors an open dialog.
	tokens := NewTokenSet(th)
	accent := ColorPopupTitle
	switch spec.Severity {
	case ConfirmPromptDanger:
		accent = ColorError
	case ConfirmPromptWarning:
		accent = ColorWarning
	}

	// Body rows: question, optional detail, buttons, keyboard hint. Text
	// wraps at the dialog's width, so a phone sheet reflows it too.
	question := dialogLabel(th, "confirm/question", spec.Question, ColorFg, cell.AttrBold)
	question.SetWrap(true, 0)
	bodyChildren := []Component{question}
	if strings.TrimSpace(spec.Detail) != "" || spec.DetailRows != nil {
		bodyChildren = append(bodyChildren, dialogLabel(th, "confirm/sp1", " ", ColorFg, 0))
		if spec.DetailRows != nil {
			// Literal rows, for example paths with repeated spaces.
			for i, line := range spec.DetailRows {
				bodyChildren = append(bodyChildren, dialogLabel(th, "confirm/detail-"+itoa(i), line, ColorMuted, 0))
			}
		} else {
			detail := dialogLabel(th, "confirm/detail", spec.Detail, ColorMuted, 0)
			detail.SetWrap(true, spec.DetailMaxLines)
			bodyChildren = append(bodyChildren, detail)
		}
	}
	if spec.Progress != nil {
		spec.Progress.SetTokens(tokens)
		bodyChildren = append(bodyChildren, spec.Progress)
	}
	bodyChildren = append(bodyChildren, dialogLabel(th, "confirm/sp2", " ", ColorFg, 0))

	if spec.Option != nil {
		spec.Option.SetTokens(tokens)
		option := NewStack(NewID(RootID, "confirm/option-row"), Horizontal, 0, spec.Option)
		bodyChildren = append(bodyChildren, option, dialogLabel(th, "confirm/option-gap", " ", ColorFg, 0))
	}

	// Variants come from action semantics (destructive = danger, affirmative
	// = primary, neutral = secondary). The group sizes the buttons to their
	// labels for a mouse and to touch targets for a finger.
	btns := make([]*Button, len(spec.Buttons))
	for i, b := range spec.Buttons {
		btn := NewButton(ConfirmButtonID(i), b.Label, b.ActionID)
		btn.SetTokens(tokens)
		btn.SetVariant(actionVariant(b.ActionID, spec.Severity))
		btns[i] = btn
	}
	actions := NewButtonGroup(NewID(RootID, "confirm/actions"), 2, btns...)
	actions.SetReserve(2) // the dialog's buttons wrap two columns before its edge
	bodyChildren = append(bodyChildren, actions)

	// Standard hint: navigation is uniform across every dialog in the app.
	hint := "←→ switch · enter confirm · esc cancel"
	if spec.Option != nil {
		hint = "Tab move · Space toggle · Enter confirm · Esc cancel"
	} else if spec.Width < 48 {
		hint = "←→ move · Enter OK · Esc back"
	}
	if spec.Progress != nil && len(spec.Buttons) == 1 {
		hint = "Esc · " + spec.Buttons[0].Label
	}
	hintLabel := dialogLabel(th, "confirm/hint", hint, ColorMuted, cell.AttrItalic)
	hintLabel.SetKeyHint(true)
	bodyChildren = append(bodyChildren, hintLabel)

	body := NewStack(NewID(RootID, "confirm/body"), Vertical, 0, bodyChildren...)
	// The frame is the body plus its title row and borders. The content is
	// the dialog width less borders and padding.
	contentH := body.Measure(LayoutContext{Theme: th}, Constraints{MaxW: max(1, spec.Width-6), MaxH: 1 << 12}).H
	h := max(contentH+2, 6)

	frame := NewWindowFrame(NewID(RootID, "confirm"), FrameDialog, tokens)
	frame.SetTitle(spec.Title)
	frame.SetIcon(spec.Severity.Icon(tokens.NerdFont()))
	frame.SetBorderAccent(accent)
	frame.SetClosable(false)
	frame.SetContent(body)

	cw := NewComponentWidget(th, frame, spec.Width, h)
	cw.Focus(ConfirmButtonID(spec.FocusedIndex))
	return cw
}

// wrapDetailLines wraps detail text to width, preserving explicit newlines;
// empty/blank detail yields nil. Path-like tokens without spaces break after
// '/' separators; overflow beyond maxLines (when > 0) collapses into a
// trailing "…" line.
// WrapText breaks text into lines of at most width cells at spaces, and a
// long path after a separator, as dialogs wrap their details.
func WrapText(text string, width int) []string { return wrapDetailLines(text, width, 0) }

func wrapDetailLines(detail string, width int, maxLines int) []string {
	if strings.TrimSpace(detail) == "" {
		return nil
	}
	if width < 12 {
		width = 12
	}
	var out []string
	for para := range strings.SplitSeq(detail, "\n") {
		words := strings.Fields(para)
		if len(words) == 0 {
			out = append(out, "")
			continue
		}
		line := ""
		for _, w := range words {
			for i, chunk := range splitLongToken(w, width) {
				switch {
				case line == "":
					line = chunk
				case i > 0 && utf8.RuneCountInString(line)+utf8.RuneCountInString(chunk) <= width:
					line += chunk // the rest of the same path: no space inside it
				case i == 0 && utf8.RuneCountInString(line)+1+utf8.RuneCountInString(chunk) <= width:
					line += " " + chunk
				default:
					out = append(out, line)
					line = chunk
				}
			}
		}
		if line != "" {
			out = append(out, line)
		}
	}
	if maxLines > 0 && len(out) > maxLines {
		out = append(out[:maxLines-1], "…")
	}
	return out
}

// splitLongToken breaks a token wider than width into chunks: at '/'
// separators once half full (paths), else at the hard width limit.
func splitLongToken(tok string, width int) []string {
	if utf8.RuneCountInString(tok) <= width {
		return []string{tok}
	}
	var parts []string
	cur := ""
	for _, r := range tok {
		if utf8.RuneCountInString(cur)+1 > width {
			parts = append(parts, cur)
			cur = ""
		}
		cur += string(r)
		if r == '/' && utf8.RuneCountInString(cur) >= width/2 {
			parts = append(parts, cur)
			cur = ""
		}
	}
	if cur != "" {
		parts = append(parts, cur)
	}
	return parts
}

// Unsaved-changes dialog buttons, in order.
const (
	DirtyCloseSave = iota
	DirtyCloseDiscard
	DirtyCloseCancel
)

// BuildDirtyCloseFrame is the one unsaved-changes dialog: Save, Discard,
// Cancel. Every close of a file with unsaved changes uses it.
func BuildDirtyCloseFrame(th *theme.Theme, filename string, focusedIndex int) *ComponentWidget {
	return BuildConfirmFrame(th, ConfirmFrameSpec{
		Title:    "Unsaved changes",
		Question: "Save the changes to " + filename + "?",
		Detail:   "If you discard them, your changes are lost.",
		Severity: ConfirmPromptWarning,
		Buttons: []ConfirmButtonSpec{
			{Label: "Save", ActionID: ConfirmActionSave},
			{Label: "Discard", ActionID: ConfirmActionDiscard},
			{Label: "Cancel", ActionID: ConfirmActionCancel},
		},
		FocusedIndex: focusedIndex,
		Width:        62,
	})
}

// Disk-conflict dialog buttons, in order.
const (
	DiskConflictOverwrite = iota
	DiskConflictDiscard
	DiskConflictCompare
	DiskConflictCancel
)

// BuildDiskConflictFrame is the one dialog for a file that changed on disk
// while it had unsaved changes. Save, close and every other entry point use
// it, so the choices and their words never change.
func BuildDiskConflictFrame(th *theme.Theme, filename string, focusedIndex int) *ComponentWidget {
	return BuildConfirmFrame(th, ConfirmFrameSpec{
		Title:    "File changed on disk",
		Question: filename + " changed on disk. Keep your changes?",
		Detail:   "Overwrite saves your version. Discard loads the disk version. Compare shows both, so you can choose each change.",
		Severity: ConfirmPromptWarning,
		Buttons: []ConfirmButtonSpec{
			{Label: "Overwrite", ActionID: ConfirmActionOverwrite},
			{Label: "Discard", ActionID: ConfirmActionDiscard},
			{Label: "Compare", ActionID: ConfirmActionCompare},
			{Label: "Cancel", ActionID: ConfirmActionCancel},
		},
		FocusedIndex: focusedIndex,
		Width:        66,
	})
}

// BuildTreeDeleteFrame is the Yes/No delete confirmation.
func BuildTreeDeleteFrame(th *theme.Theme, question, detail string, focusedIndex int) *ComponentWidget {
	return BuildConfirmFrame(th, ConfirmFrameSpec{
		Title:    "Delete",
		Question: question,
		Detail:   detail,
		Severity: ConfirmPromptDanger,
		Buttons: []ConfirmButtonSpec{
			{Label: "Yes", ActionID: ConfirmActionYes},
			{Label: "No", ActionID: ConfirmActionNo},
		},
		FocusedIndex: focusedIndex,
		Width:        60,
	})
}

// ConfirmButtonIndexFromID maps a component id to button index, or -1.
func ConfirmButtonIndexFromID(id ComponentID) int {
	s := string(id)
	const prefix = "confirm/btn-"
	if !strings.HasPrefix(s, prefix) {
		// may be nested under parent path
		if i := strings.LastIndex(s, prefix); i >= 0 {
			s = s[i:]
		} else {
			return -1
		}
	}
	n := strings.TrimPrefix(s, prefix)
	if n == "" {
		return -1
	}
	v := 0
	for _, r := range n {
		if r < '0' || r > '9' {
			return -1
		}
		v = v*10 + int(r-'0')
	}
	return v
}

// ConfirmActionIndex maps action IDs to button indices for dirty (3) and delete (2).
func ConfirmActionIndex(actionID string) int {
	switch actionID {
	case ConfirmActionSave, ConfirmActionYes:
		return 0
	case ConfirmActionDiscard, ConfirmActionNo:
		return 1
	case ConfirmActionCancel:
		return 2
	default:
		return -1
	}
}

// ConfirmButtonCount reports the number of action buttons in a confirm frame.
func ConfirmButtonCount(cw *ComponentWidget) int {
	if cw == nil || cw.Host() == nil {
		return 0
	}
	count := 0
	for cw.Host().Component(ConfirmButtonID(count)) != nil {
		count++
	}
	return count
}

// MoveConfirmFocus shifts button focus by delta within the dialog's host,
// wrapping at the ends, without rebuilding the component tree. Returns the
// new focused index, or -1 when the dialog is not a confirm frame.
// The repaint is bridged through onVisualChange so the WM compositor picks
// the new focus fill (Host.MarkPaint alone never reaches the stale surface).
func MoveConfirmFocus(cw *ComponentWidget, delta int, count int) int {
	next := -1
	changed := confirmVisualChange(cw, func() bool {
		if cw == nil || cw.Host() == nil || count <= 0 {
			return false
		}
		cur := max(ConfirmButtonIndexFromID(cw.Host().Focused()), 0)
		next = ((cur+delta)%count + count) % count
		return cw.Host().Focus(ConfirmButtonID(next))
	})
	if !changed {
		return -1
	}
	return next
}

// SetConfirmFocus focuses a specific confirm button (mouse hover/click path)
// without a tree rebuild. Returns false when the index is invalid.
func SetConfirmFocus(cw *ComponentWidget, index int) bool {
	changed := confirmVisualChange(cw, func() bool {
		if cw == nil || cw.Host() == nil || index < 0 {
			return false
		}
		return cw.Host().Focus(ConfirmButtonID(index))
	})
	return changed
}

// SetConfirmHover sets the hovered confirm button (mouse path), leaving
// keyboard focus untouched: hover paints the subtle ColorHover fill while
// the focused button keeps the accent fill; the two states stay distinct
// per the control-state language. index < 0 clears hover. Returns true when
// the hover target changed.
func SetConfirmHover(cw *ComponentWidget, index int) bool {
	if cw == nil || cw.Host() == nil {
		return false
	}
	id := RootID
	if index >= 0 {
		id = ConfirmButtonID(index)
	}
	changed := cw.Host().Hovered() != id
	cw.Host().SetHovered(id)
	if changed {
		cw.MarkContentDirty()
	}
	return changed
}

// confirmVisualChange runs fn and marks the owning FloatingWindow's content
// dirty afterwards. The WM composites floating windows from cached surfaces
// and only re-renders content when contentDirty is set; Host-level paint
// flags do not cross that boundary, so visual changes from keyboard/hover
// must be bridged here.
func confirmVisualChange(cw *ComponentWidget, fn func() bool) bool {
	changed := fn()
	if changed && cw != nil {
		cw.MarkContentDirty()
	}
	return changed
}

// dialogLabel is one dialog text row: its ink is a role and its background
// is the frame's fill beneath it, so both follow a theme switch.
func dialogLabel(th *theme.Theme, id, text string, role SemanticColor, attr cell.Attrs) *Label {
	lab := NewLabel(NewID(RootID, id), text, th)
	lab.SetStyle(cell.NoColor, cell.NoColor, attr)
	lab.SetColorRole(role)
	return lab
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
