// Package termstream frames one terminal session between a browser and the
// shell that a Crude core hosts for it. A stream carries terminal bytes in
// both directions and a few control frames: the viewer's size, desktop
// notifications and their activation, and the reason a session ends.
//
// A frame is a kind byte, a uvarint payload length and the payload. Frames
// travel inside an end-to-end device link, so this package does no crypto
// and trusts no length: every decode is bounded by MaxPayload.
package termstream

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sync"
)

// Version is the stream version a viewer sends in its Hello. A shell refuses
// any other version with a Close frame.
const Version = 1

// MaxPayload bounds one frame's payload. Output is split to fit.
const MaxPayload = 32 << 10

// Kind names a frame.
type Kind byte

const (
	// KindHello opens a stream from the viewer: version and size.
	KindHello Kind = 1
	// KindInput carries terminal input bytes from the viewer.
	KindInput Kind = 2
	// KindResize carries the viewer's new size.
	KindResize Kind = 3
	// KindEvent carries a viewer event, such as a clicked notification.
	KindEvent Kind = 4
	// KindAttach tells a running shell that a new viewer took the session:
	// the shell redraws everything for the viewer's size.
	KindAttach Kind = 5

	// KindOutput carries terminal output bytes to the viewer.
	KindOutput Kind = 16
	// KindNotify shows a desktop notification on the viewer.
	KindNotify Kind = 17
	// KindWithdraw removes a notification the shell showed before.
	KindWithdraw Kind = 18
	// KindClose ends the stream and says why.
	KindClose Kind = 19
	// KindKeyboard asks a touch viewer to show or hide its on-screen
	// keyboard. The payload is one Keyboard mode byte.
	KindKeyboard Kind = 20
	// KindPickFiles asks the viewer to let the person choose files on the
	// device. The viewer offers the chosen files as a drop (OSC 72) at the
	// cell in the payload, so the shell reviews them like any other drop.
	KindPickFiles Kind = 21
	// KindTouch tells a touch viewer what fingers can do on the screen now
	// (Touch): which parts they move and zoom, and where text is selected.
	KindTouch Kind = 22
)

// Keyboard modes of KindKeyboard. A viewer that does not know a mode shows
// its keyboard for any mode except KeyboardHidden.
const (
	// KeyboardHidden puts the on-screen keyboard away.
	KeyboardHidden byte = 0
	// KeyboardText shows the keyboard for prose: a message, a search, a name.
	KeyboardText byte = 1
	// KeyboardKeys shows the keyboard for code or a terminal, with Esc, Tab,
	// Ctrl and the arrow keys beside it.
	KeyboardKeys byte = 2
	// KeyboardNumber shows the digits, for a number in a form.
	KeyboardNumber byte = 3
)

// Cell is a zero-based cell of the viewer's grid.
type Cell struct {
	X int `json:"x"`
	Y int `json:"y"`
}

// EncodeCell encodes a PickFiles payload.
func EncodeCell(c Cell) []byte {
	return binary.AppendUvarint(binary.AppendUvarint(nil, uint64(max(c.X, 0))), uint64(max(c.Y, 0)))
}

// DecodeCell decodes a PickFiles payload.
func DecodeCell(p []byte) (Cell, error) {
	d := decoder{p: p}
	c := Cell{X: d.int(), Y: d.int()}
	return c, d.finish()
}

// ErrFrame reports a frame that breaks the format.
var ErrFrame = errors.New("termstream: malformed frame")

// Frame is one decoded frame. Data is owned by the caller.
type Frame struct {
	Kind Kind
	Data []byte
}

// Reader decodes frames from a byte stream.
type Reader struct{ r *bufio.Reader }

// NewReader reads frames from r.
func NewReader(r io.Reader) *Reader { return &Reader{r: bufio.NewReaderSize(r, 16<<10)} }

// Read returns the next frame. A stream that ends between frames returns
// io.EOF; one that ends inside a frame returns io.ErrUnexpectedEOF.
func (r *Reader) Read() (Frame, error) {
	kind, err := r.r.ReadByte()
	if err != nil {
		return Frame{}, err
	}
	size, err := binary.ReadUvarint(r.r)
	if err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return Frame{}, err
	}
	if size > MaxPayload {
		return Frame{}, fmt.Errorf("%w: payload of %d bytes", ErrFrame, size)
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r.r, data); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return Frame{}, err
	}
	return Frame{Kind: Kind(kind), Data: data}, nil
}

// Writer encodes frames to a byte stream. Its methods are safe for
// concurrent use: each frame is written whole.
type Writer struct {
	mu  sync.Mutex
	w   io.Writer
	buf []byte
}

// NewWriter writes frames to w.
func NewWriter(w io.Writer) *Writer { return &Writer{w: w} }

// Write sends one frame. A payload over MaxPayload is refused.
func (w *Writer) Write(kind Kind, payload []byte) error {
	if len(payload) > MaxPayload {
		return fmt.Errorf("%w: payload of %d bytes", ErrFrame, len(payload))
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf[:0], byte(kind))
	w.buf = binary.AppendUvarint(w.buf, uint64(len(payload)))
	w.buf = append(w.buf, payload...)
	_, err := w.w.Write(w.buf)
	if cap(w.buf) > 4*MaxPayload {
		w.buf = nil
	}
	return err
}

// Output writes terminal bytes, split into frames that fit MaxPayload.
func (w *Writer) Output(p []byte) error {
	for len(p) > 0 {
		n := min(len(p), MaxPayload)
		if err := w.Write(KindOutput, p[:n]); err != nil {
			return err
		}
		p = p[n:]
	}
	return nil
}

// OutputWriter adapts the Writer's Output to an io.Writer for a terminal
// program. Each Write becomes whole frames.
func (w *Writer) OutputWriter() io.Writer { return outputWriter{w} }

type outputWriter struct{ w *Writer }

func (o outputWriter) Write(p []byte) (int, error) {
	if err := o.w.Output(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Size is a viewer's terminal size in cells and in pixels. Pixels are zero
// when the viewer does not know them.
type Size struct {
	Cols, Rows    int
	Width, Height int
}

// maxCells bounds a size: no real screen has more than this many cells on a
// side, and a shell must never allocate for a hostile size.
const maxCells = 4096

// Valid reports whether the size is usable for a terminal.
func (s Size) Valid() bool {
	return s.Cols > 0 && s.Rows > 0 && s.Cols <= maxCells && s.Rows <= maxCells &&
		s.Width >= 0 && s.Height >= 0 && s.Width <= 16*maxCells*8 && s.Height <= 16*maxCells*8
}

// Hello is the first frame of a viewer.
type Hello struct {
	Version int
	Size    Size
}

// Event is something the viewer saw happen.
type Event struct {
	// Kind is one of the Event constants.
	Kind string
	// Key names the notification the event is about.
	Key string
}

// Viewer event kinds.
const (
	// EventActivated reports that the person clicked a notification.
	EventActivated = "activated"
	// EventNotificationsReady reports that the viewer can show notifications.
	EventNotificationsReady = "notifications-ready"
	// EventNotificationsDenied reports that the person refused notifications.
	EventNotificationsDenied = "notifications-denied"
	// EventNotificationsUnavailable reports that the browser cannot show
	// notifications here, for example on a page that is not secure.
	EventNotificationsUnavailable = "notifications-unavailable"
	// EventPointer reports the pointing device the person uses now, in Key:
	// PointerTouch or PointerMouse. A viewer sends it after each connect and
	// when the person changes devices.
	EventPointer = "pointer"
	// EventGesture reports what fingers do, or the device's Back, in Key
	// (Gesture.Key).
	EventGesture = "gesture"
	// EventKeyboard reports whether the on-screen keyboard covers part of
	// the viewer, in Key: KeyboardShown or KeyboardGone. The person can put
	// the keyboard away without the shell asking.
	EventKeyboard = "keyboard"
	// EventLink reports the round trip between the core and the viewer's
	// device, in Key as whole microseconds. The core that serves the viewer
	// sends it; the viewer does not measure.
	EventLink = "link"
)

// States of EventKeyboard.
const (
	KeyboardShown = "shown"
	KeyboardGone  = "gone"
)

// Pointing devices of EventPointer.
const (
	PointerTouch = "touch"
	PointerMouse = "mouse"
)

// Names of an EventGesture. The viewer reports what fingers do; the shell
// decides what it means. A gesture that moves comes again for each step, with
// its whole way since it began, so a late reader needs only the newest one.
const (
	// GestureDrag is a finger that moves sideways. The drag ends with a flick
	// to one side (GestureSwipeRight, GestureSwipeLeft) or without one
	// (GestureDragEnd). Up and down come as wheel input.
	GestureDrag       = "drag"
	GestureDragEnd    = "drag-end"
	GestureSwipeRight = "swipe-right"
	GestureSwipeLeft  = "swipe-left"
	// GestureBack is the Back key or Back swipe of the device.
	GestureBack = "back"
	// GesturePan is a finger that moves a TouchArea any way, and GestureZoom
	// two fingers on one. Their ends carry how far a flick throws it.
	GesturePan     = "pan"
	GesturePanEnd  = "pan-end"
	GestureZoom    = "zoom"
	GestureZoomEnd = "zoom-end"
	// GesturePick is a long press. The finger that stays down moves the end
	// of a text selection (GesturePickMove), and so does a finger on a handle
	// of the selection (GesturePickGrab). GesturePickEnd is the last finger.
	GesturePick     = "pick"
	GesturePickGrab = "pick-grab"
	GesturePickMove = "pick-move"
	GesturePickEnd  = "pick-end"
	// GestureDraw is a finger that draws in a TouchArea with Draws. Its first
	// report starts a stroke, and GestureDrawCancel drops it: a second finger
	// came to move the page.
	GestureDraw       = "draw"
	GestureDrawEnd    = "draw-end"
	GestureDrawCancel = "draw-cancel"
)

// Gesture is one report of a finger.
type Gesture struct {
	Name string `json:"name"`
	// Columns and Rows are how far it went, right and down positive: for a
	// drag from where it became one, for an end how far a flick throws.
	Columns float64 `json:"columns,omitempty"`
	Rows    float64 `json:"rows,omitempty"`
	// Scale is the size of a zoom, 1 where it began.
	Scale float64 `json:"scale,omitempty"`
	// X and Y are the cell where a drag, pan or zoom began, or where the
	// finger of a pick is now.
	X int `json:"x,omitempty"`
	Y int `json:"y,omitempty"`
	// Finger tells two fingers of a pick apart: 0 or 1. Last is the end of
	// the selection that a grabbed handle belongs to.
	Finger int  `json:"finger,omitempty"`
	Last   bool `json:"last,omitempty"`
	// Path is where a drawing finger went since the last report: columns and
	// rows from the top left of the screen, with parts of cells.
	Path [][2]float64 `json:"path,omitempty"`
}

// maxGesturePath bounds the points of one report.
const maxGesturePath = 1 << 10

// maxGesture bounds how far one gesture can go, in cells or as a scale.
const maxGesture = 1 << 14

// Key encodes a gesture for an EventGesture.
func (g Gesture) Key() string {
	text, _ := json.Marshal(g)
	return string(text)
}

// ParseGesture reads the key of an EventGesture. A key it cannot read is a
// gesture without a name, which means nothing.
func ParseGesture(key string) Gesture {
	var g Gesture
	if json.Unmarshal([]byte(key), &g) != nil {
		return Gesture{}
	}
	bound := func(v float64) float64 { return max(-maxGesture, min(v, maxGesture)) }
	g.Columns, g.Rows, g.Scale = bound(g.Columns), bound(g.Rows), max(0, bound(g.Scale))
	g.X, g.Y, g.Finger = max(0, min(g.X, maxGesture)), max(0, min(g.Y, maxGesture)), max(0, min(g.Finger, 1))
	g.Path = g.Path[:min(len(g.Path), maxGesturePath)]
	for i, at := range g.Path {
		g.Path[i] = [2]float64{max(0, bound(at[0])), max(0, bound(at[1]))}
	}
	return g
}

// Touch is what fingers can do on the shell's screen now (KindTouch). The
// viewer follows a finger from its first step, so it must know this before.
type Touch struct {
	Areas []TouchArea `json:"areas,omitempty"`
	// Picked has the ends of the selected text, for the handles.
	Picked *Picked `json:"picked,omitempty"`
}

// TouchArea is a page, picture or scene that follows fingers both ways
// (Columns and Rows), and two fingers zoom. One finger draws in it when Draws
// is set, and two fingers move it.
type TouchArea struct {
	X       int  `json:"x"`
	Y       int  `json:"y"`
	W       int  `json:"w"`
	H       int  `json:"h"`
	Columns bool `json:"columns,omitempty"`
	Rows    bool `json:"rows,omitempty"`
	Draws   bool `json:"draws,omitempty"`
}

// Picked has the edges of a text selection: the first character starts at
// First and the last one ends before Last. An end out of view is nil.
type Picked struct {
	First *Cell `json:"first,omitempty"`
	Last  *Cell `json:"last,omitempty"`
}

// EncodeTouch encodes a KindTouch payload.
func EncodeTouch(t Touch) []byte {
	text, _ := json.Marshal(t)
	return text
}

// DecodeTouch decodes a KindTouch payload.
func DecodeTouch(p []byte) (Touch, error) {
	var t Touch
	if err := json.Unmarshal(p, &t); err != nil {
		return Touch{}, fmt.Errorf("%w: touch: %w", ErrFrame, err)
	}
	return t, nil
}

// Notification is a desktop notification for the viewer to show. A later
// one with the same Key replaces it.
type Notification struct {
	Key, Title, Body string
	// Quiet replaces the notification without a new banner or sound.
	Quiet bool
	// Silent shows the banner without the system sound.
	Silent bool
}

// Close says why a stream ends.
type Close struct {
	// Reason is one of the Close constants.
	Reason string
	// Message is a short sentence for the person.
	Message string
}

// Close reasons.
const (
	CloseExited   = "exited"   // the shell quit
	CloseReplaced = "replaced" // the device opened the shell in another tab
	CloseRevoked  = "revoked"  // the device was removed or remote access turned off
	CloseFailed   = "failed"   // the shell could not start or stopped with an error
	CloseVersion  = "version"  // the viewer speaks another stream version
)

// EncodeHello encodes a Hello payload.
func EncodeHello(h Hello) []byte {
	return EncodeSize(h.Size, binary.AppendUvarint(nil, uint64(h.Version)))
}

// DecodeHello decodes a Hello payload.
func DecodeHello(p []byte) (Hello, error) {
	d := decoder{p: p}
	h := Hello{Version: d.int()}
	h.Size = d.size()
	return h, d.finish()
}

// EncodeSize appends a Size payload to dst.
func EncodeSize(s Size, dst []byte) []byte {
	for _, v := range []int{s.Cols, s.Rows, s.Width, s.Height} {
		dst = binary.AppendUvarint(dst, uint64(max(v, 0)))
	}
	return dst
}

// DecodeSize decodes a Size payload.
func DecodeSize(p []byte) (Size, error) {
	d := decoder{p: p}
	s := d.size()
	return s, d.finish()
}

// EncodeEvent encodes an Event payload.
func EncodeEvent(e Event) []byte { return appendString(appendString(nil, e.Kind), e.Key) }

// DecodeEvent decodes an Event payload.
func DecodeEvent(p []byte) (Event, error) {
	d := decoder{p: p}
	e := Event{Kind: d.string(), Key: d.string()}
	return e, d.finish()
}

const (
	notifySilent byte = 1 << iota
	notifyQuiet
)

// EncodeNotification encodes a Notify payload.
func EncodeNotification(n Notification) []byte {
	out := appendString(appendString(appendString(nil, n.Key), n.Title), n.Body)
	var flags byte
	if n.Silent {
		flags |= notifySilent
	}
	if n.Quiet {
		flags |= notifyQuiet
	}
	return append(out, flags)
}

// DecodeNotification decodes a Notify payload.
func DecodeNotification(p []byte) (Notification, error) {
	d := decoder{p: p}
	n := Notification{Key: d.string(), Title: d.string(), Body: d.string()}
	flags := d.byte()
	n.Silent, n.Quiet = flags&notifySilent != 0, flags&notifyQuiet != 0
	if flags&^(notifySilent|notifyQuiet) != 0 {
		d.err = ErrFrame
	}
	return n, d.finish()
}

// EncodeClose encodes a Close payload.
func EncodeClose(c Close) []byte { return appendString(appendString(nil, c.Reason), c.Message) }

// DecodeClose decodes a Close payload.
func DecodeClose(p []byte) (Close, error) {
	d := decoder{p: p}
	c := Close{Reason: d.string(), Message: d.string()}
	return c, d.finish()
}

func appendString(dst []byte, s string) []byte {
	dst = binary.AppendUvarint(dst, uint64(len(s)))
	return append(dst, s...)
}

// decoder reads fields and remembers the first error.
type decoder struct {
	p   []byte
	err error
}

func (d *decoder) uvarint() uint64 {
	if d.err != nil {
		return 0
	}
	v, n := binary.Uvarint(d.p)
	if n <= 0 {
		d.err = ErrFrame
		return 0
	}
	d.p = d.p[n:]
	return v
}

func (d *decoder) int() int {
	v := d.uvarint()
	if v > math.MaxInt32 {
		d.err = ErrFrame
		return 0
	}
	return int(v)
}

func (d *decoder) size() Size {
	return Size{Cols: d.int(), Rows: d.int(), Width: d.int(), Height: d.int()}
}

func (d *decoder) string() string {
	n := d.uvarint()
	if d.err != nil {
		return ""
	}
	if n > uint64(len(d.p)) {
		d.err = ErrFrame
		return ""
	}
	s := string(d.p[:n])
	d.p = d.p[n:]
	return s
}

func (d *decoder) byte() byte {
	if d.err != nil {
		return 0
	}
	if len(d.p) == 0 {
		d.err = ErrFrame
		return 0
	}
	b := d.p[0]
	d.p = d.p[1:]
	return b
}

func (d *decoder) finish() error {
	if d.err == nil && len(d.p) != 0 {
		d.err = ErrFrame
	}
	return d.err
}
