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
	// KindKeyboard asks a touch viewer to show (1) or hide (0) its
	// on-screen keyboard: the focus moved into or out of text.
	KindKeyboard Kind = 20
)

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
	// EventGesture reports a swipe the viewer recognized, named in Key.
	EventGesture = "gesture"
)

// Pointing devices of EventPointer.
const (
	PointerTouch = "touch"
	PointerMouse = "mouse"
)

// Gestures of EventGesture. The viewer reports only the direction of a
// horizontal swipe; the shell decides what it means.
const (
	GestureSwipeRight = "swipe-right"
	GestureSwipeLeft  = "swipe-left"
)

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
