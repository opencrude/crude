package hostterm

import "crude/internal/termstream"

// KeyboardPolicy decides when a touch viewer's on-screen keyboard comes up,
// for every program on a hosted terminal (the startup page and the shell).
// The keyboard comes up only when the person taps into text, or opens a
// popup whose purpose is typing. Navigation never summons it, even when the
// new screen focuses a field. A tap anywhere else puts it away and keeps
// the focus and the draft; the next tap in the field brings it back.
// Moving the focus out of text puts it away too.
//
// The owner of each program supplies what only it knows: whether a press
// began in text (measured before the press changes the layout) and which
// keyboard the focus needs now.
type KeyboardPolicy struct {
	requested   byte // the last mode sent to the viewer
	shown       bool // the viewer's own report
	hiding      bool // a hide request waits for the viewer's report
	pressInText bool
}

// Press records whether a finger press began in text.
func (p *KeyboardPolicy) Press(inText bool) { p.pressInText = inText }

// SetShown records the viewer's report. It reports whether it changed.
func (p *KeyboardPolicy) SetShown(shown bool) bool {
	if p.shown == shown {
		return false
	}
	p.shown = shown
	if !shown {
		p.requested, p.hiding = termstream.KeyboardHidden, false
	}
	return true
}

// Shown reports whether the viewer's keyboard is up.
func (p *KeyboardPolicy) Shown() bool { return p.shown }

// Typing reports that the person can type, so fields show a caret: the
// keyboard is up, or Crude asked for it and the viewer did not report it
// gone. A viewer can miss a floating, split or short keyboard.
func (p *KeyboardPolicy) Typing() bool {
	return p.shown && !p.hiding || p.requested != termstream.KeyboardHidden
}

// Reset forgets the requests, for example when the person picks up a mouse.
func (p *KeyboardPolicy) Reset() {
	p.requested, p.hiding, p.pressInText = termstream.KeyboardHidden, false, false
}

// Next returns the keyboard request to send after one message, if any.
// mode is the keyboard the focus needs now (termstream.KeyboardHidden when
// the focus takes no text); tapped reports a finger release; typing
// reports that a popup made for typing just opened.
func (p *KeyboardPolicy) Next(mode byte, tapped, typing bool) (byte, bool) {
	if typing && !tapped {
		// A press opened a popup for typing (a menu row runs on the
		// press): the release belongs to the same tap, not to a tap
		// elsewhere.
		p.pressInText = true
	}
	inText := p.pressInText
	if tapped {
		p.pressInText = false
	}
	up := p.requested != termstream.KeyboardHidden || p.shown && !p.hiding
	switch {
	case mode == termstream.KeyboardHidden:
		if !up {
			return 0, false
		}
	case tapped && inText, typing:
	case tapped:
		if !up {
			return 0, false
		}
		mode = termstream.KeyboardHidden
	case p.requested != termstream.KeyboardHidden && p.requested != mode:
		// Code after prose: add or remove the key bar.
	default:
		return 0, false
	}
	p.requested, p.hiding = mode, mode == termstream.KeyboardHidden
	return mode, true
}
