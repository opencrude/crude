// Package shellinput provides the native chat-input shell surface.
package shellinput

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/input"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

const (
	ScreenID ui.ComponentID = "shellinput"
	AreaID   ui.ComponentID = "shellinput/area"
	SlashID  ui.ComponentID = "shellinput/slash"
	ChipsID  ui.ComponentID = "shellinput/chips"
)

// Screen paints the chat composer chrome: separator, reference chips,
// TextArea, and slash-command List into a Host surface.
type Screen struct {
	ui.Base
	th             *theme.Theme
	tokens         *ui.TokenSet
	model          *input.Model
	width          int
	height         int
	hint           draftHint
	actions        ui.ActionSpans
	action, target string
	phone          bool
	rangeHeader    bool // a desktop rule above the text
	attach         bool // the viewer can offer files from its device
	finger         bool // SetFinger
	voice          VoiceLine
	panel          bool          // the conversation has its whole panel
	controls       VoiceControls // of the panel
	controlsX      int           // first column that the panel's state leaves free
}

type draftHint struct {
	name, attach      string
	steering, blocked bool
	// texts are the desktop hints, longest first; the composer shows the
	// longest one that fits, so a narrow pane never cuts a word.
	texts []string
	touch string
}

// New creates a chat-input shell screen.
func New(th *theme.Theme) *Screen {
	return NewWithID(th, ScreenID)
}

// NewWithID mounts a session-owned composer without sharing hit-test identity.
func NewWithID(th *theme.Theme, id ui.ComponentID) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	return &Screen{
		Base:   ui.NewBase(id),
		th:     th,
		tokens: ui.NewTokenSet(th),
	}
}

// Bind attaches the live input model for the next layout/paint pass.
func (s *Screen) Bind(m *input.Model) { s.model = m }

// SetHint follows the recipient and action of the mounted composer. attach
// is the live Attach File shortcut; empty when no key is bound. A desktop
// hint names both ways to attach, because neither is visible otherwise.
func (s *Screen) SetHint(name string, steering, blocked bool, attach string) {
	if name == "" {
		name = "the agent"
	}
	if h := s.hint; h.name != name || h.steering != steering || h.blocked != blocked || h.attach != attach {
		var text string
		switch {
		case blocked:
			text = "Draft your next message."
		case steering:
			text = "Write a note for " + name + "."
		default:
			text = "Write a message to " + name + ". Enter to send."
		}
		texts := []string{text + " Right-click to attach files.", text}
		if attach != "" {
			short := "To " + name
			if blocked {
				short = "Draft"
			} else if steering {
				short = "Note for " + name
			}
			texts = []string{
				text + " " + attach + " or right-click to attach files.",
				text + " " + attach + " or right-click to attach.",
				text + " " + attach + " to attach.",
				short + " · " + attach + " to attach",
				short,
			}
		}
		touch := "Message " + name + "…"
		if steering {
			touch = "Follow up with " + name + "…"
		}
		if blocked {
			touch = "Draft a message…"
		}
		s.hint = draftHint{name: name, attach: attach, steering: steering, blocked: blocked, texts: texts, touch: touch}
	}
	if s.model != nil {
		// The footer reads the same state as the placeholder, including
		// when an operation settles without another composer keystroke.
		s.model.SetState(steering, blocked)
		s.applyHint()
	}
}

// SetFinger says that the person has no keyboard or mouse: a phone, also while
// its composer is one plain line. Call it before SetHint.
func (s *Screen) SetFinger(on bool) { s.finger = on }

// applyHint shows the touch hint on a phone, else the longest desktop hint
// that fits inside the composer's one-cell padding.
func (s *Screen) applyHint() {
	if s.model == nil || len(s.hint.texts) == 0 {
		return
	}
	if s.phone || s.finger {
		s.model.SetPlaceholder(s.hint.touch)
		return
	}
	text := ""
	for _, candidate := range s.hint.texts {
		if s.width <= 0 || rendering.VisibleWidth(candidate) <= s.width-2-s.model.ComposerActionBounds(s.width, 1).W {
			text = candidate
			break
		}
	}
	s.model.TextEditor().SetPlaceholder(text)
}

// SetTokens updates runtime theme tokens.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	if s.model != nil {
		s.model.SetTokens(tokens)
	}
}

// SetTheme replaces the active theme.
func (s *Screen) SetTheme(th *theme.Theme) {
	if th == nil {
		return
	}
	s.th = th
	s.tokens = ui.NewTokenSet(th)
	if s.model != nil {
		s.model.SetTheme(th)
		s.model.SetTokens(s.tokens)
	}
}

// SetWidth follows the composer's width and refits the hint.
func (s *Screen) SetWidth(w int) {
	if s.width != w {
		s.width = w
		s.applyHint()
	}
}

// ContentHeight returns the number of rows the shell consumes for width.
func (s *Screen) ContentHeight(width int) int {
	if s.model == nil {
		return 1
	}
	return s.model.ShellHeight(width)
}

// SetComposerAction binds the action to the same draft or run as the editor.
func (s *Screen) SetComposerAction(phone bool, action, target string) bool {
	changed := s.phone != phone || s.action != action || s.target != target
	s.phone, s.action, s.target = phone, action, target
	return changed
}

// AcceptsText keeps taps inside the draft precise beside its action.
func (s *Screen) AcceptsText() bool { return s.model != nil }

// PickableText is the draft, for a finger (ui.PickableTextProvider).
func (s *Screen) PickableText() ui.PickableText {
	if s.model == nil {
		return nil
	}
	return s.model
}

// CopySelection copies the selected part of the draft with its attachments,
// as Ctrl+C does.
func (s *Screen) CopySelection() tea.Cmd {
	if s.model == nil {
		return nil
	}
	return s.model.CopySelection()
}

// Children returns the inline action when it fits beside the draft.
func (s *Screen) Children() []ui.Component { return s.actions.Children() }

func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	h := 1
	if s.model != nil {
		h = s.model.ShellHeight(cs.MaxW)
	}
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: h})
}

// Layout places the text and its action in separate hit areas.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.width = r.W
	s.height = r.H
	s.actions.Begin(s.ID(), s.tokens)
	if s.model != nil {
		s.model.LayoutShell(r.W, r.H)
		// The keyboard can reduce a phone to a plain strip. It uses the
		// desktop action, but the first row belongs to the draft, not a count.
		s.rangeHeader = !ctx.Phone() && !s.phone && s.model.TextBounds().Y > 0
		if s.phone {
			s.panel = false
			s.layoutPhoneControls(ctx, r)
			s.actions.End()
			return
		}
		if s.panel = s.voiceShown() && r.H >= voicePanelRows; s.panel {
			s.layoutVoice(ctx, r)
			s.actions.End()
			return
		}
		if b := s.model.ComposerActionBounds(r.W, r.H); !b.Empty() && s.action != "" {
			label, style := input.SendControl(s.tokens, "")
			if voice, ok := voiceButtons[s.action]; ok {
				label = voice.icon.Prefix(s.tokens.NerdFont(), voice.label)
				style.Tooltip = voice.tip
				if s.action == ActionEndTalk {
					style.Fill = ui.ColorError
				}
			} else if s.hint.steering {
				label, style = input.SendControl(s.tokens, "Note")
				style.Tooltip = "Send follow-up"
			}
			s.actions.Place(ctx, b, label, s.action, s.target, style)
		}
	}
	s.actions.End()
}

// layoutPhoneControls mounts the phone composer's controls: Attach inside
// the field's leading edge and Send (or Stop) as a rounded button on the
// right margin. Send stays in place and dims when there is nothing to send.
func (s *Screen) layoutPhoneControls(ctx ui.LayoutContext, r ui.Rect) {
	nerd := s.tokens.NerdFont()
	if b := s.model.AttachBounds(r.W, r.H); !b.Empty() && s.attach {
		icon := ui.AttachIcon.ForFont(nerd)
		// The target names this composer, where the chosen files arrive.
		s.actions.Place(ctx, b, centred(largeIcon(icon), b.W), "phone.attach", string(s.ID()), ui.SpanStyle{Surface: ui.ColorPopupSubtleBg, Ink: ui.ColorMuted, Tooltip: "Attach files"})
	}
	b := s.model.ComposerActionBounds(r.W, r.H)
	if b.Empty() {
		return
	}
	id, icon, fill, tip := s.action, ui.ActionIcon{Text: "↑", Nerd: "\uf1d8"}.ForFont(nerd), ui.ColorAccent, "Send"
	if voice, ok := voiceButtons[id]; ok {
		icon, tip = ui.ActionIcon{Text: voice.touch, Nerd: voice.icon.Nerd}.ForFont(nerd), voice.tip
		if id == ActionEndTalk {
			fill = ui.ColorError
		}
	}
	switch id {
	case "phone.stop":
		icon, fill, tip = ui.ActionIcon{Text: "■", Nerd: "\uf04d"}.ForFont(nerd), ui.ColorError, "Stop"
	case "":
		id, fill = "phone.send", ui.ColorPopupSubtleBg
	}
	ink := ui.ColorBg
	if fill == ui.ColorPopupSubtleBg {
		ink = ui.ColorMuted
	}
	s.actions.Place(ctx, b, centred(largeIcon(icon), b.W), id, s.target, ui.SpanStyle{Surface: fill, Behind: ui.ColorBg, Rounded: true, Ink: ink, Bold: true, Tooltip: tip, Disabled: s.action == ""})
}

// largeIcon asks the page to draw a Nerd Font icon large, as every icon of
// a phone's touch controls is (ui.PaintLargeIcon).
func largeIcon(icon string) string {
	return ui.LargeIcon(icon, ui.LargeIconMark)
}

// centred pads an icon to sit on the middle column of width cells.
func centred(icon string, width int) string {
	w := rendering.VisibleWidth(icon)
	left := max(0, (width-w)/2)
	return strings.Repeat(" ", left) + icon + strings.Repeat(" ", max(0, width-left-w))
}

// SetAttach offers Attach in the phone composer when the viewer can send
// files from its device.
func (s *Screen) SetAttach(on bool) bool {
	changed := s.attach != on
	s.attach = on
	return changed
}

func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	b := s.Bounds()
	if b.Empty() || buf == nil || s.model == nil {
		return
	}
	bg := s.tokens.Color(ui.ColorBg)
	ui.FillRect(buf, ox, oy, b, cell.BlankCell(bg))
	if ctx.CaretHidden {
		ctx.Focused = false // a quiet field, with its placeholder
	}
	s.model.PaintShell(buf, ox+b.X, oy+b.Y, b.W, b.H, ctx)
	s.paintVoice(buf, ox+b.X, oy+b.Y, ctx)
	if s.model.Sending() {
		// The submitted draft stays intact until the core's receipt; dim it so
		// Enter is acknowledged on the very next frame. The chat status strip
		// names the state ("Sending"); the composer carries no status text.
		muted := s.tokens.Color(ui.ColorMuted)
		for y := oy + b.Y; y < oy+b.Y+b.H; y++ {
			for x := ox + b.X; x < ox+b.X+b.W; x++ {
				c := buf.Get(x, y)
				if c.Width > 0 && c.Char != ' ' && c.Char != 0 {
					c.FG = muted
					buf.Set(x, y, c)
				}
			}
		}
	}
	if first, last, total := s.model.ComposerViewport(); s.rangeHeader && first > 0 && last-first+1 < total {
		hint := fmt.Sprintf("↑↓ %d–%d/%d", first, last, total)
		pad, available := ui.ContentInset(b.W, s.tokens.PadLR())
		if rendering.VisibleWidth(hint) <= available {
			buf.WriteString(ox+b.X+pad, oy+b.Y, hint, s.tokens.Color(ui.ColorMuted), bg, 0)
		}
	}
}

func (s *Screen) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if s.model == nil {
		return ui.EventResult{}
	}
	return s.model.HandleShell(ctx, evt)
}

// CancelPointerCapture resets the composer's drag/selection state when the Host
// revokes pointer capture (another window claimed the pointer, slot hidden).
// Without it the TextArea's drag flag outlived the capture and the viewmodel
// kept routing pointer events into the composer.
func (s *Screen) CancelPointerCapture() {
	if s.model != nil {
		s.model.CancelPointerCapture()
	}
}

func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleTextInput, Label: "Chat input"}
}

func (s *Screen) PaintTestBuffer(w, h int) *surface.CellBuffer {
	buf := surface.NewCellBuffer(w, h)
	s.Layout(ui.LayoutContext{}, ui.Rect{W: w, H: h})
	s.Paint(buf, 0, 0, ui.PaintContext{Focused: true})
	return buf
}

func PlainRow(buf *surface.CellBuffer, y, maxW int) string {
	if buf == nil {
		return ""
	}
	var b strings.Builder
	for x := 0; x < maxW && x < buf.Width(); x++ {
		c := buf.Get(x, y)
		if c.Char != 0 {
			b.WriteRune(c.Char)
		}
	}
	return strings.TrimRight(b.String(), " ")
}
