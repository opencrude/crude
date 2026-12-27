package shellinput

import (
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// The composer button's actions for an empty draft in or before a spoken
// conversation.
const (
	ActionTalk    = "voice.talk"     // start, or take the turn
	ActionEndTurn = "voice.end_turn" // send what the person said
	ActionEndTalk = "voice.stop"
	ActionTurns   = "voice.turns" // change between hands-free and push to talk
)

type voiceButton struct {
	icon              ui.ActionIcon
	touch, label, tip string // touch is the icon without a Nerd Font
}

var voiceButtons = map[string]voiceButton{
	ActionTalk:    {icon: ui.ActionIcon{Nerd: "\uf130"}, touch: "T", label: "Talk", tip: "Talk"},
	ActionEndTurn: {icon: ui.ActionIcon{Nerd: "\uf1d8"}, touch: "↑", label: "Send", tip: "Send what you said"},
	ActionEndTalk: {icon: ui.ActionIcon{Nerd: "\uf00d"}, touch: "×", label: "End", tip: "End the conversation"},
}

// VoiceLine is the state of a spoken conversation. It takes the place of the
// empty field with one more row: a wave that follows the sound, live captions,
// and whose turn it is.
type VoiceLine struct {
	Active  bool
	Level   float64 // sound level, 0 to 1
	Phase   float64 // position of the wave
	State   string
	Hint    string // what the person can do now
	Speaker string // who said Words
	Theirs  bool   // the agent said Words
	Live    bool   // Words still arrive
	Words   string // the end stays visible
	Reply   bool   // the agent speaks
	Wait    bool   // nobody speaks: a calm wave shows that work goes on
	Switch  string // the other way to take turns, or empty
	Target  string // the conversation that the controls belong to
}

const voicePanelRows = 3 // rule, captions, state

// VoiceRows is the height that a conversation wants for an empty composer that
// has empty rows without one, or zero. A phone field grows by one row, so it
// holds the captions and the state.
func VoiceRows(phone bool, line VoiceLine, empty int) int {
	switch {
	case !line.Active:
		return 0
	case phone:
		return empty + 1
	}
	return voicePanelRows
}

// SetVoice shows the conversation in the empty field. It reports a change.
func (s *Screen) SetVoice(line VoiceLine) bool {
	changed := s.voice != line
	s.voice = line
	return changed
}

// VoiceControls are the controls that a panel had room for.
type VoiceControls struct{ Primary, End, Turns bool }

// VoicePanel reports the controls of the last layout.
func (s *Screen) VoicePanel() VoiceControls {
	if !s.panel {
		return VoiceControls{}
	}
	return s.controls
}

// voiceWave is the width of the wave beside the words. A narrow composer gives
// this room to the words and shows a small wave after the state.
func voiceWave(width int) int {
	if width < 44 {
		return 0
	}
	return min(18, width/6)
}

func (s *Screen) voiceShown() bool {
	return s.voice.Active && s.model != nil && !s.model.HasDraftText()
}

// layoutVoice mounts the panel's controls on its last row: the turn, the end of
// the conversation, and the other way to take turns, in the order that room
// is given to them.
func (s *Screen) layoutVoice(ctx ui.LayoutContext, r ui.Rect) {
	pad, width := ui.ContentInset(r.W, s.tokens.PadLR())
	x, y := pad+width, r.H-1
	place := func(label, action, target string, style ui.SpanStyle) bool {
		w := rendering.VisibleWidth(label)
		if x-w < pad+voiceWave(width)+14 {
			return false // the state needs the room
		}
		x -= w
		s.actions.Place(ctx, ui.Rect{X: x, Y: y, W: w, H: 1}, label, action, target, style)
		x -= 3
		return true
	}
	s.controls = VoiceControls{}
	if button, ok := voiceButtons[s.action]; ok {
		style := ui.SpanStyle{Surface: ui.ColorBg, Ink: ui.ColorAccent, Bold: true, Tooltip: button.tip}
		if s.action == ActionEndTalk {
			style.Ink = ui.ColorError
		}
		// All labels take the room of the longest, so the icon never moves.
		label := button.label + strings.Repeat(" ", max(0, 4-rendering.VisibleWidth(button.label)))
		s.controls.Primary = place(button.icon.Prefix(s.tokens.NerdFont(), label), s.action, s.target, style)
		s.controls.End = s.controls.Primary && s.action == ActionEndTalk
	}
	if !s.controls.End {
		end := voiceButtons[ActionEndTalk]
		s.controls.End = place(end.icon.Prefix(s.tokens.NerdFont(), end.label), ActionEndTalk, s.voice.Target, ui.SpanStyle{Surface: ui.ColorBg, Ink: ui.ColorError, Tooltip: end.tip})
	}
	if s.voice.Switch != "" {
		label := ui.ActionIcon{Nerd: "\uf0ec"}.Prefix(s.tokens.NerdFont(), s.voice.Switch)
		s.controls.Turns = place(label, ActionTurns, s.voice.Target, ui.SpanStyle{Surface: ui.ColorBg, Ink: ui.ColorMuted, Tooltip: s.voice.Switch})
	}
	s.controlsX = x
}

func (s *Screen) voiceInk() cell.Color {
	switch {
	case s.voice.Wait:
		return s.tokens.Color(ui.ColorMuted)
	case s.voice.Reply:
		return s.tokens.Color(ui.ColorAccent2)
	}
	return s.tokens.Color(ui.ColorAccent)
}

// paintVoice draws the conversation over the empty field.
func (s *Screen) paintVoice(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	if !s.voiceShown() {
		return
	}
	b := s.Bounds()
	switch field := s.model.PhoneFieldBounds(b.W, b.H); {
	case s.phone && field.H >= 4:
		lead := 2
		if s.attach { // Attach stays at the leading edge
			lead = max(lead, s.model.AttachBounds(b.W, b.H).W)
		}
		inner := ui.Rect{X: ox + field.X + lead, Y: oy + field.Y + 1, W: field.W - lead - 2, H: 2}
		s.paintVoicePanel(buf, inner, inner.X+inner.W)
	case !s.phone && s.panel:
		pad, width := ui.ContentInset(b.W, s.tokens.PadLR())
		s.paintVoicePanel(buf, ui.Rect{X: ox + pad, Y: oy + 1, W: width, H: 2}, ox+s.controlsX)
	default:
		r := s.model.TextBounds()
		r.X, r.Y, r.H = r.X+ox, r.Y+oy, 1
		if ctx.Focused {
			r.X, r.W = r.X+2, r.W-2 // the caret keeps the first column
		}
		if r.W >= 4 {
			bg := buf.Get(r.X, r.Y).BG
			ui.FillRect(buf, 0, 0, r, cell.BlankCell(bg))
			s.paintVoiceState(buf, r.X, r.Y, r.X+r.W, s.voice.Hint, bg)
		}
	}
}

// paintVoicePanel fills the two rows of r: a wave at the left, the captions
// above, and the state below up to end. Before the first words the hint takes
// the place of the captions.
func (s *Screen) paintVoicePanel(buf *surface.CellBuffer, r ui.Rect, end int) {
	bg := buf.Get(r.X, r.Y).BG
	ui.FillRect(buf, 0, 0, ui.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}, cell.BlankCell(bg))
	ui.FillRect(buf, 0, 0, ui.Rect{X: r.X, Y: r.Y + 1, W: end - r.X, H: 1}, cell.BlankCell(bg))
	x := r.X
	wave := ui.VoiceWave{Level: s.voice.Level, Phase: s.voice.Phase, Ink: s.voiceInk(), Bg: bg}
	if w := voiceWave(r.W); w > 0 {
		wave.Paint(buf, ui.Rect{X: r.X, Y: r.Y, W: w, H: 2})
		x += w + 2
	} else if w := min(smallWave, end-x-rendering.VisibleWidth(s.voice.State)-2); w >= smallWave/2 {
		// The words need their whole row. The room after the state shows that
		// the microphone hears the person.
		wave.Paint(buf, ui.Rect{X: end - w, Y: r.Y + 1, W: w, H: 1})
		end -= w + 2
	}
	if s.voice.Words == "" {
		buf.WriteString(x, r.Y, rendering.TruncateLine(s.voice.Hint, max(0, r.X+r.W-x)), s.tokens.Color(ui.ColorMuted), bg, 0)
		s.paintVoiceState(buf, x, r.Y+1, end, "", bg)
		return
	}
	ink := ui.ColorAccent
	if s.voice.Theirs {
		ink = ui.ColorAccent2
	}
	who := rendering.TruncateLine(s.voice.Speaker, r.W/4)
	buf.WriteString(x, r.Y, who, s.tokens.Color(ink), bg, cell.AttrBold)
	words := x + rendering.VisibleWidth(who) + 2
	s.paintCaption(buf, words, r.Y, max(0, r.X+r.W-words), bg)
	s.paintVoiceState(buf, x, r.Y+1, end, s.voice.Hint, bg)
}

// smallWave is the full width of the wave in a narrow composer.
const smallWave = 8

// captionGlow is how many of the newest cells of live words light up.
const captionGlow = 16

// paintCaption writes the words quietly. While they arrive the newest ones are
// bright, and the oldest fade out at the edge where they leave.
func (s *Screen) paintCaption(buf *surface.CellBuffer, x, y, width int, bg cell.Color) {
	text := rendering.TruncateStart(s.voice.Words, width)
	total, column := rendering.VisibleWidth(text), 0
	bright, muted := s.tokens.Color(ui.ColorFg), s.tokens.Color(ui.ColorMuted)
	leaving := strings.HasPrefix(text, "…")
	for text != "" {
		cluster, w := rendering.FirstGrapheme(text)
		if cluster == "" {
			return
		}
		ink := muted
		if left := total - column - w; s.voice.Live && left < captionGlow {
			ink = muted.Blend(bright, 1-float32(left)/captionGlow)
		} else if leaving && column < captionGlow {
			ink = bg.Blend(muted, 0.35+0.65*float32(column)/captionGlow)
		}
		buf.WriteString(x+column, y, cluster, ink, bg, 0)
		column += w
		text = text[len(cluster):]
	}
}

func (s *Screen) paintVoiceState(buf *surface.CellBuffer, x, y, end int, hint string, bg cell.Color) {
	state := rendering.TruncateLine(s.voice.State, max(0, end-x))
	buf.WriteString(x, y, state, s.tokens.Color(ui.ColorFg), bg, cell.AttrBold)
	x += rendering.VisibleWidth(state) + 2
	if hint != "" && rendering.VisibleWidth(hint) <= end-x {
		buf.WriteString(x, y, hint, s.tokens.Color(ui.ColorMuted), bg, 0)
	}
}
