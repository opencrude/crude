package ui

import (
	"unicode"
	"unicode/utf8"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
)

// TextPromptFieldID is the focused TextField id inside the frame.
const TextPromptFieldID = "text-prompt/field"

// TextPromptActionsID is the row of buttons below the field.
const TextPromptActionsID ComponentID = "text-prompt/actions"

// BuildTextPromptFrame builds the shared WindowFrame-backed text dialog used by
// file create/rename, attachment rename and go to line. It is
// the reference surface on the unified WindowFrame chrome path.
func BuildTextPromptFrame(th *theme.Theme, st *TextPromptState) *ComponentWidget {
	if st == nil {
		st = NewTextPromptState(TextPromptGeneric, "Prompt", "", "")
	}
	tokens := NewTokenSet(th)
	w := TextPromptPopupWidth(st)
	h := TextPromptPopupHeight(st)
	body := TextPromptBody(th, st)
	frame := NewWindowFrame(NewID(RootID, "text-prompt"), FrameDialog, tokens)
	frame.SetTitle(st.Title)
	if tokens.NerdFont() {
		frame.SetIcon(kindIcon(st.Kind))
	}
	frame.SetClosable(false)
	frame.SetContent(body)
	frame.quietTitle = true
	cw := NewComponentWidget(th, frame, w, h)
	cw.Focus(ComponentID(TextPromptFieldID))
	return cw
}

// TextPromptBody shares the bound field and validation copy without imposing
// modal chrome. Editor rename uses it inside an anchored transient popover.
func TextPromptBody(th *theme.Theme, st *TextPromptState) Component {
	st.SyncFromEdit()
	tokens := NewTokenSet(th)
	// Body: prompt label and input field. Colors are semantic tokens, as in
	// every other dialog. A rejected value states
	// why in the guidance row, where the accepted input normally stands, so
	// the dialog itself says what to do next.
	guidance, guidanceColor := st.Prompt, ColorMuted
	if st.Error != "" {
		guidance, guidanceColor = sentenceStart(st.Error), ColorError
	}
	promptLabel := dialogLabel(th, "text-prompt/prompt", guidance, guidanceColor, 0)

	placeholder := st.Example
	switch st.Kind {
	case TextPromptNewFile:
		placeholder = "filename"
	case TextPromptNewFolder:
		placeholder = "folder"
	case TextPromptRename:
		placeholder = "new name"
	case TextPromptGoToLine:
		placeholder = "42"
	case TextPromptComment:
		placeholder = "comment"
	case TextPromptAbbreviation:
		placeholder = "p"
	case TextPromptSecret:
		placeholder = "Server URL"
	}

	field := NewTextField(ComponentID(TextPromptFieldID), tokens)
	field.SetPassword(st.Kind == TextPromptSecret)
	field.SetPrompt("")
	field.SetPlaceholder(placeholder)
	field.SetSubmitAction("") // Enter handled by viewmodel
	if st.Edit == nil {
		st.Edit = NewTextEdit()
		st.Edit.SetValue(st.Value)
	}
	// The field edits the prompt's TextEdit itself (value, caret, selection).
	field.BindEdit(st.Edit)

	title := NewDialogHead("text-prompt/title", "", ColorFg, st.Title, tokens)
	rows := []Component{title, promptLabel, dialogLabel(th, "text-prompt/gap", " ", ColorFg, 0),
		&fieldBox{Base: NewBase(NewID(RootID, "text-prompt/box")), field: field, tokens: tokens}}
	bar := NewActionBar(TextPromptActionsID, tokens,
		ActionBarButton{Label: st.SubmitLabel, Action: ConfirmActionYes, Variant: VariantPrimary, Enabled: true},
		ActionBarButton{Label: "Cancel", Action: ConfirmActionCancel, Variant: VariantSecondary, Enabled: true})
	bar.SetAlignEnd(true)
	rows = append(rows, NewInset(NewID(RootID, "text-prompt/actions-pad"), theme.Insets{Top: 1}, bar))
	icon := ""
	if tokens.NerdFont() {
		icon = kindIcon(st.Kind)
	}
	return newDialogBody(NewID(RootID, "text-prompt/body"), icon, ColorMuted, tokens, rows, nil)
}

// fieldBox gives the text field of a dialog the box of a form field, with a
// blank column inside both ends. For a finger it is as high as a touch target,
// with the text in the middle.
type fieldBox struct {
	Base
	field  *TextField
	tokens *TokenSet
	inset  int
	touch  bool
}

func (b *fieldBox) Children() []Component { return []Component{b.field} }

func (b *fieldBox) SetTokens(tokens *TokenSet) { b.tokens = tokens }

func (b *fieldBox) Measure(ctx LayoutContext, cs Constraints) Size {
	if ctx.Touch {
		return cs.ClampSize(Size{W: cs.MaxW, H: PhoneTargetRows})
	}
	return cs.ClampSize(Size{W: cs.MaxW, H: b.field.Measure(ctx, cs).H})
}

func (b *fieldBox) Layout(ctx LayoutContext, r Rect) {
	b.SetBounds(r)
	b.inset, b.touch = 0, ctx.Touch && r.H == PhoneTargetRows && r.W > 8
	switch {
	case b.touch:
		b.inset = PhoneMargin
		b.field.Layout(ctx, Rect{X: b.inset, Y: r.H / 2, W: r.W - 2*b.inset, H: 1})
		return
	case r.W > 8:
		b.inset = 1
	}
	b.field.Layout(ctx, Rect{X: b.inset, W: r.W - 2*b.inset, H: r.H})
}

func (b *fieldBox) Paint(buf *surface.CellBuffer, ox, oy int, _ PaintContext) {
	r := b.Bounds()
	if b.inset == 0 || r.Empty() || b.tokens == nil {
		b.field.ClearBackgroundColor()
		return
	}
	fill := fieldFill(b.tokens, ColorPopupBg, true)
	b.field.SetBackgroundColor(fill)
	if b.touch {
		PaintRoundedRect(buf, ox, oy, r, fill, b.tokens.Color(ColorPopupBg), b.tokens)
		return
	}
	if r.H == 1 && b.tokens.Chips() {
		PaintPlace(buf, Rect{X: ox + r.X, Y: oy + r.Y, W: r.W, H: 1}, fill, b.tokens.Color(ColorPopupBg), b.tokens)
		return
	}
	FillRect(buf, ox, oy, r, cell.BlankCell(fill))
}

func (b *fieldBox) Handle(EventContext, Event) EventResult { return EventResult{} }

func (b *fieldBox) Semantics() Semantics { return Semantics{Role: RoleGroup} }

// sentenceStart renders a rejection message as dialog copy: the guidance row
// reads as a sentence, while the message itself stays a conventional lowercase
// Go error.
func sentenceStart(message string) string {
	r, size := utf8.DecodeRuneInString(message)
	if size == 0 {
		return message
	}
	return string(unicode.ToUpper(r)) + message[size:]
}

// TextPromptField returns the bound name field of a framed text prompt.
func TextPromptField(cw interface{ Root() Component }) *TextField {
	if cw == nil {
		return nil
	}
	return findTextField(cw.Root(), ComponentID(TextPromptFieldID))
}

func findTextField(c Component, id ComponentID) *TextField {
	if c == nil {
		return nil
	}
	if tf, ok := c.(*TextField); ok && c.ID() == id {
		return tf
	}
	if p, ok := c.(Parent); ok {
		for _, ch := range p.Children() {
			if found := findTextField(ch, id); found != nil {
				return found
			}
		}
	}
	return nil
}
