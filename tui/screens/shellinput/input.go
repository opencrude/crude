// Package shellinput provides the native chat-input shell surface.
package shellinput

import (
	"fmt"
	"strings"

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

// applyHint shows the touch hint on a phone, else the longest desktop hint
// that fits inside the composer's one-cell padding.
func (s *Screen) applyHint() {
	if s.model == nil || len(s.hint.texts) == 0 {
		return
	}
	if s.phone {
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
	s.model.TextEditor().SetUnfocusedPlaceholder(text)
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
		if b := s.model.ComposerActionBounds(r.W, r.H); !b.Empty() && (s.phone || s.action != "") {
			label, id, ink := "Send", s.action, ui.ColorAccent
			if id == "phone.stop" {
				label, ink = "Stop", ui.ColorError
			}
			if id == "" {
				id = "phone.send"
			}
			surface := ui.ColorPopupBg
			tip := label
			if !s.phone {
				surface = ui.ColorBg
				if s.hint.steering {
					label, tip = "Note", "Send follow-up"
				}
				if s.tokens.NerdFont() {
					label = ui.ActionIcon{Nerd: "\uf1d8"}.Prefix(true, label)
				}
			}
			s.actions.Place(ctx, b, label, id, s.target, ui.SpanStyle{Surface: surface, Ink: ink, PadLeft: 1, Bold: true, Tooltip: tip, Disabled: s.action == ""})
		}
	}
	s.actions.End()
}

func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	b := s.Bounds()
	if b.Empty() || buf == nil || s.model == nil {
		return
	}
	bg := s.tokens.Color(ui.ColorBg)
	if s.phone {
		bg = s.tokens.Color(ui.ColorPopupBg)
	}
	ui.FillRect(buf, ox, oy, b, cell.BlankCell(bg))
	s.model.PaintShell(buf, ox+b.X, oy+b.Y, b.W, b.H, ctx)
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
	if first, last, total := s.model.ComposerViewport(); first > 0 && last-first+1 < total {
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
