package browsersession

import (
	"bytes"
	"encoding/base64"
	"strconv"
	"sync"
)

// The browser terminal (ghostty-web) parses and draws text. It has no Kitty
// graphics, and it cannot know the page's pixel geometry or reach the
// clipboard with the person's consent. The filter takes those few sequences
// out of the shell's output before the terminal sees them and turns them
// into calls on a display. Every other byte passes through unchanged, in
// order, however the output is split into frames.

// display receives what the filter takes out of the output.
type display interface {
	// Terminal writes bytes to the terminal emulator.
	Terminal(p []byte)
	// Reply sends bytes back to the shell, as a terminal answers a query.
	Reply(p []byte)
	// Graphics carries one Kitty graphics change.
	Graphics(change GraphicsChange)
	// Clipboard copies text that the shell set with OSC 52.
	Clipboard(text string)
	// Drop requests bytes from a specific browser file offer.
	Drop(fields string)
}

type filterState uint8

const (
	stateGround       filterState = iota
	stateEscape                   // after ESC
	stateCSI                      // ESC [ collecting a control sequence
	stateOSC                      // ESC ] collecting the first bytes
	stateOSCData                  // collecting OSC 52 clipboard or OSC 72 drop
	stateOSCPass                  // passing another OSC sequence through
	stateAPC                      // ESC _ collecting the first byte
	stateAPCData                  // collecting a Kitty graphics command
	stateAPCDrop                  // discarding a graphics command that is too long
	stateAPCPass                  // passing another APC sequence through
	stateStringEscape             // ESC inside a string sequence
)

const (
	maxCSI = 64
	// maxGraphicsCommand bounds one Kitty APC sequence. Crude sends chunks
	// of 4096 base64 bytes; other programs keep to the same chunk size.
	maxGraphicsCommand = 64 << 10
	// maxClipboard bounds one OSC 52 copy, in base64 bytes.
	maxClipboard = 1 << 20
)

// geometry is the terminal's size, which the filter reports to the shell.
type geometry struct {
	cols, rows            int
	cellWidth, cellHeight int // device pixels
}

type outputFilter struct {
	display display
	state   filterState
	// back is the state a string sequence returns to after an ESC that does
	// not end it.
	back   filterState
	seq    []byte
	out    []byte
	images imageDecoder

	mu       sync.Mutex // guards geometry, which the page changes
	geometry geometry
}

func (f *outputFilter) setGeometry(g geometry) {
	f.mu.Lock()
	f.geometry = g
	f.mu.Unlock()
}

func newOutputFilter(d display) *outputFilter {
	return &outputFilter{display: d, images: newImageDecoder()}
}

// write processes one piece of output.
func (f *outputFilter) write(p []byte) {
	for len(p) > 0 {
		switch f.state {
		case stateGround, stateAPCData, stateAPCDrop:
			// Text and the data of pictures are long runs without an ESC.
			if run := f.run(p); run > 0 {
				p = p[run:]
				continue
			}
		}
		f.step(p[0])
		p = p[1:]
	}
	f.flush()
}

// run takes the bytes up to the next ESC as step would, one by one. It returns
// how many it took.
func (f *outputFilter) run(p []byte) int {
	if f.state == stateAPCDrop && f.back == stateOSCData {
		return 0 // a BEL ends this one too
	}
	n := bytes.IndexByte(p, 0x1b)
	if n < 0 {
		n = len(p)
	}
	switch f.state {
	case stateGround:
		f.emit(p[:n]...)
	case stateAPCData:
		n = min(n, maxGraphicsCommand-len(f.seq))
		f.seq = append(f.seq, p[:n]...)
	}
	return n
}

func (f *outputFilter) flush() {
	if len(f.out) > 0 {
		f.display.Terminal(f.out)
		f.out = f.out[:0]
	}
	if cap(f.out) > 64<<10 {
		f.out = nil
	}
}

// emit hands a whole sequence or byte to the terminal.
func (f *outputFilter) emit(p ...byte) { f.out = append(f.out, p...) }

func (f *outputFilter) step(b byte) {
	switch f.state {
	case stateGround:
		if b == 0x1b {
			f.state, f.seq = stateEscape, append(f.seq[:0], b)
			return
		}
		f.emit(b)
	case stateEscape:
		f.seq = append(f.seq, b)
		switch b {
		case '[':
			f.state = stateCSI
		case ']':
			f.state = stateOSC
		case '_':
			f.state = stateAPC
		case 0x1b:
			f.emit(f.seq[0])
			f.seq = f.seq[:1]
		default:
			f.emit(f.seq...)
			f.state = stateGround
		}
	case stateCSI:
		f.seq = append(f.seq, b)
		if b >= 0x40 && b <= 0x7e {
			if !f.answerWindowQuery(f.seq) {
				f.emit(f.seq...)
			}
			f.state = stateGround
		} else if b == 0x1b {
			// ESC cancels the control sequence and starts the next one,
			// which may be one the filter takes out.
			f.emit(f.seq[:len(f.seq)-1]...)
			f.state, f.seq = stateEscape, append(f.seq[:0], b)
		} else if len(f.seq) > maxCSI {
			f.emit(f.seq...)
			f.state = stateGround
		}
	case stateOSC:
		f.seq = append(f.seq, b)
		const clipboard = "\x1b]52;"
		const drop = "\x1b]72;"
		if len(f.seq) < len(clipboard) && (bytes.HasPrefix([]byte(clipboard), f.seq) || bytes.HasPrefix([]byte(drop), f.seq)) {
			return
		}
		if bytes.Equal(f.seq, []byte(clipboard)) || bytes.Equal(f.seq, []byte(drop)) {
			f.state = stateOSCData
			return
		}
		f.emit(f.seq...)
		f.state = stateOSCPass
		f.endPassedString(b, stateOSCPass)
	case stateOSCPass, stateAPCPass:
		f.emit(b)
		f.endPassedString(b, f.state)
	case stateOSCData:
		switch {
		case b == 0x07:
			f.finishOSC()
			f.state = stateGround
		case b == 0x1b:
			f.state, f.back = stateStringEscape, stateOSCData
		case len(f.seq) < maxClipboard:
			f.seq = append(f.seq, b)
		default:
			f.state, f.back = stateAPCDrop, stateOSCData // drop the rest of an oversized copy
		}
	case stateAPC:
		if b == 'G' {
			f.state, f.seq = stateAPCData, f.seq[:0]
			return
		}
		f.seq = append(f.seq, b)
		f.emit(f.seq...)
		f.state = stateAPCPass
		f.endPassedString(b, stateAPCPass)
	case stateAPCData:
		switch {
		case b == 0x1b:
			f.state, f.back = stateStringEscape, stateAPCData
		case len(f.seq) < maxGraphicsCommand:
			f.seq = append(f.seq, b)
		default:
			f.state, f.back = stateAPCDrop, stateAPCData
		}
	case stateAPCDrop:
		if b == 0x1b {
			f.state, f.back = stateStringEscape, stateAPCDrop
		} else if b == 0x07 && f.back == stateOSCData {
			f.state = stateGround
		}
	case stateStringEscape:
		if b != '\\' {
			// An ESC that does not end the string starts a new sequence;
			// the unfinished one is lost, as in a terminal.
			f.state, f.seq = stateEscape, append(f.seq[:0], 0x1b)
			f.step(b)
			return
		}
		switch f.back {
		case stateAPCData:
			f.flush()
			f.runGraphics(f.seq)
		case stateOSCData:
			f.finishOSC()
		}
		f.state = stateGround
	}
	if cap(f.seq) > maxClipboard+64 && f.state == stateGround {
		f.seq = nil
	}
}

// endPassedString follows a string sequence that passes through: BEL ends
// an OSC; ESC \ ends either kind.
func (f *outputFilter) endPassedString(b byte, state filterState) {
	switch {
	case b == 0x07 && state == stateOSCPass:
		f.state = stateGround
	case b == 0x1b:
		f.state = stateGround
		// The ESC is already emitted; the terminal ends the string at
		// the next byte. Watch that byte as an escape of our own.
		f.out = f.out[:len(f.out)-1]
		f.seq = append(f.seq[:0], 0x1b)
		f.state = stateEscape
	}
}

// answerWindowQuery answers the XTWINOPS size reports from the page's real
// geometry, which only the page knows.
func (f *outputFilter) answerWindowQuery(seq []byte) bool {
	f.mu.Lock()
	g := f.geometry
	f.mu.Unlock()
	if g.cols <= 0 || g.rows <= 0 {
		return false
	}
	var a, b int
	var code string
	switch string(seq) {
	case "\x1b[14t":
		if g.cellWidth <= 0 || g.cellHeight <= 0 {
			return false
		}
		code, a, b = "4", g.rows*g.cellHeight, g.cols*g.cellWidth
	case "\x1b[16t":
		if g.cellWidth <= 0 || g.cellHeight <= 0 {
			return false
		}
		code, a, b = "6", g.cellHeight, g.cellWidth
	case "\x1b[18t":
		code, a, b = "8", g.rows, g.cols
	default:
		return false
	}
	f.flush()
	f.display.Reply([]byte("\x1b[" + code + ";" + strconv.Itoa(a) + ";" + strconv.Itoa(b) + "t"))
	return true
}

func (f *outputFilter) finishOSC() {
	body := f.seq[len("\x1b]52;"):]
	if f.seq[2] == '7' {
		if len(body) <= 128 {
			f.flush()
			f.display.Drop(string(body))
		}
		return
	}
	f.copyToClipboard(body)
}

func (f *outputFilter) copyToClipboard(body []byte) {
	// OSC 52 ; <selection> ; <base64>. A query ("?") asks the terminal to
	// reveal the clipboard; a browser shell never answers it.
	_, data, ok := bytes.Cut(body, []byte(";"))
	if !ok || string(data) == "?" {
		return
	}
	text, err := base64.StdEncoding.DecodeString(string(data))
	if err != nil {
		return
	}
	f.flush()
	f.display.Clipboard(string(text))
}

func (f *outputFilter) runGraphics(command []byte) {
	changes, response := f.images.run(command)
	for _, change := range changes {
		f.display.Graphics(change)
	}
	if response != nil {
		f.display.Reply(response)
	}
}
