package termstream

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"sync"
	"testing"
)

func TestFramesRoundTripInOrder(t *testing.T) {
	var wire bytes.Buffer
	w := NewWriter(&wire)
	frames := []Frame{
		{Kind: KindHello, Data: EncodeHello(Hello{Version: Version, Size: Size{Cols: 80, Rows: 24, Width: 640, Height: 384}})},
		{Kind: KindInput, Data: []byte("ls\r")},
		{Kind: KindResize, Data: EncodeSize(Size{Cols: 40, Rows: 70}, nil)},
		{Kind: KindEvent, Data: EncodeEvent(Event{Kind: EventActivated, Key: "build"})},
		{Kind: KindNotify, Data: EncodeNotification(Notification{Key: "build", Title: "Build", Body: "Done", Quiet: true})},
		{Kind: KindOutput, Data: nil},
		{Kind: KindClose, Data: EncodeClose(Close{Reason: CloseExited, Message: "The shell quit."})},
	}
	for _, f := range frames {
		if err := w.Write(f.Kind, f.Data); err != nil {
			t.Fatal(err)
		}
	}
	r := NewReader(&wire)
	for i, want := range frames {
		got, err := r.Read()
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		if got.Kind != want.Kind || !bytes.Equal(got.Data, want.Data) {
			t.Fatalf("frame %d = %v %q, want %v %q", i, got.Kind, got.Data, want.Kind, want.Data)
		}
	}
	if _, err := r.Read(); err != io.EOF {
		t.Fatalf("after last frame: %v, want io.EOF", err)
	}
}

func TestReaderBounds(t *testing.T) {
	header := func(kind Kind, size uint64) []byte {
		return binary.AppendUvarint([]byte{byte(kind)}, size)
	}
	full := append(header(KindOutput, MaxPayload), bytes.Repeat([]byte{'x'}, MaxPayload)...)
	if f, err := NewReader(bytes.NewReader(full)).Read(); err != nil || len(f.Data) != MaxPayload {
		t.Fatalf("payload at the limit: %d bytes, %v", len(f.Data), err)
	}
	for name, wire := range map[string][]byte{
		"over the limit":  header(KindOutput, MaxPayload+1),
		"huge length":     header(KindOutput, math.MaxUint64),
		"varint overflow": append([]byte{byte(KindOutput)}, bytes.Repeat([]byte{0xff}, 11)...),
	} {
		_, err := NewReader(bytes.NewReader(wire)).Read()
		if err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("%s: %v, want a frame error", name, err)
		}
	}
	for name, wire := range map[string][]byte{
		"kind only":       {byte(KindInput)},
		"partial length":  {byte(KindInput), 0x80},
		"partial payload": append(header(KindInput, 4), 'a', 'b'),
	} {
		if _, err := NewReader(bytes.NewReader(wire)).Read(); err != io.ErrUnexpectedEOF {
			t.Errorf("%s: %v, want io.ErrUnexpectedEOF", name, err)
		}
	}
}

func TestWriterRefusesOversizePayload(t *testing.T) {
	var wire bytes.Buffer
	err := NewWriter(&wire).Write(KindInput, make([]byte, MaxPayload+1))
	if !errors.Is(err, ErrFrame) || wire.Len() != 0 {
		t.Fatalf("oversize write: %v, %d bytes written", err, wire.Len())
	}
}

func TestOutputSplitsIntoWholeFrames(t *testing.T) {
	var wire bytes.Buffer
	w := NewWriter(&wire)
	data := bytes.Repeat([]byte("0123456789"), (2*MaxPayload+17)/10+1)
	n, err := w.OutputWriter().Write(data)
	if err != nil || n != len(data) {
		t.Fatalf("output write = %d, %v", n, err)
	}
	r := NewReader(&wire)
	var got []byte
	frames := 0
	for {
		f, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if f.Kind != KindOutput || len(f.Data) > MaxPayload {
			t.Fatalf("frame %d: kind %v, %d bytes", frames, f.Kind, len(f.Data))
		}
		got = append(got, f.Data...)
		frames++
	}
	if !bytes.Equal(got, data) || frames != 3 {
		t.Fatalf("%d frames, %d bytes, want 3 frames and %d bytes", frames, len(got), len(data))
	}
}

type failingWriter struct{ after int }

func (f *failingWriter) Write(p []byte) (int, error) {
	if f.after == 0 {
		return 0, io.ErrClosedPipe
	}
	f.after--
	return len(p), nil
}

func TestOutputReportsWriteError(t *testing.T) {
	w := NewWriter(&failingWriter{after: 1})
	n, err := w.OutputWriter().Write(make([]byte, MaxPayload+1))
	if !errors.Is(err, io.ErrClosedPipe) || n != 0 {
		t.Fatalf("output write = %d, %v, want 0 and the carrier error", n, err)
	}
}

// Frames written from many goroutines arrive whole: no frame is interleaved
// with another.
func TestConcurrentWritesStayWhole(t *testing.T) {
	pr, pw := io.Pipe()
	w := NewWriter(pw)
	const writers, each = 8, 50
	var wg sync.WaitGroup
	for i := range writers {
		wg.Go(func() {
			payload := bytes.Repeat([]byte{byte('a' + i)}, 1000+i*997)
			for range each {
				if err := w.Write(KindOutput, payload); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	go func() { wg.Wait(); pw.Close() }()
	r := NewReader(pr)
	count := 0
	for {
		f, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if len(f.Data) == 0 || bytes.Count(f.Data, f.Data[:1]) != len(f.Data) || len(f.Data) != 1000+int(f.Data[0]-'a')*997 {
			t.Fatalf("frame %d is mixed or cut: %d bytes", count, len(f.Data))
		}
		count++
	}
	if count != writers*each {
		t.Fatalf("%d frames, want %d", count, writers*each)
	}
}

func TestPayloadsRoundTrip(t *testing.T) {
	hello := Hello{Version: Version, Size: Size{Cols: 4096, Rows: 1, Width: 0, Height: 9}}
	if got, err := DecodeHello(EncodeHello(hello)); err != nil || got != hello {
		t.Fatalf("hello = %+v, %v", got, err)
	}
	event := Event{Kind: EventNotificationsDenied, Key: "ключ"}
	if got, err := DecodeEvent(EncodeEvent(event)); err != nil || got != event {
		t.Fatalf("event = %+v, %v", got, err)
	}
	for _, n := range []Notification{
		{Key: "a", Title: "Tests", Body: "142 passed"},
		{Key: "b", Silent: true},
		{Key: "c", Quiet: true, Silent: true, Body: strings.Repeat("é", 500)},
	} {
		if got, err := DecodeNotification(EncodeNotification(n)); err != nil || got != n {
			t.Fatalf("notification = %+v, %v, want %+v", got, err, n)
		}
	}
	closing := Close{Reason: CloseRevoked, Message: "This device was removed."}
	if got, err := DecodeClose(EncodeClose(closing)); err != nil || got != closing {
		t.Fatalf("close = %+v, %v", got, err)
	}
}

func TestPayloadDecodersRejectMalformed(t *testing.T) {
	notification := EncodeNotification(Notification{Key: "k"})
	cases := map[string]func() error{
		"hello missing size": func() error { _, err := DecodeHello([]byte{1}); return err },
		"hello trailing":     func() error { _, err := DecodeHello(append(EncodeHello(Hello{Version: 1}), 0)); return err },
		"size over int32": func() error {
			_, err := DecodeSize(binary.AppendUvarint(EncodeSize(Size{}, nil)[:3], math.MaxInt32+1))
			return err
		},
		"event string past end": func() error { _, err := DecodeEvent([]byte{5, 'a'}); return err },
		"notify missing flags":  func() error { _, err := DecodeNotification(notification[:len(notification)-1]); return err },
		"notify unknown flag": func() error {
			bad := bytes.Clone(notification)
			bad[len(bad)-1] = 4
			_, err := DecodeNotification(bad)
			return err
		},
		"close trailing": func() error { _, err := DecodeClose(append(EncodeClose(Close{}), 'x')); return err },
		"empty":          func() error { _, err := DecodeClose(nil); return err },
	}
	for name, decode := range cases {
		if err := decode(); !errors.Is(err, ErrFrame) {
			t.Errorf("%s: %v, want ErrFrame", name, err)
		}
	}
	if s, err := DecodeSize(binary.AppendUvarint(EncodeSize(Size{}, nil)[:3], math.MaxInt32)); err != nil || s.Height != math.MaxInt32 {
		t.Fatalf("size at int32 limit = %+v, %v", s, err)
	}
}

func TestSizeValid(t *testing.T) {
	for _, tc := range []struct {
		size Size
		ok   bool
	}{
		{Size{Cols: 80, Rows: 24}, true},
		{Size{Cols: 4096, Rows: 4096, Width: 16 * 4096 * 8, Height: 16 * 4096 * 8}, true},
		{Size{Cols: 0, Rows: 24}, false},
		{Size{Cols: 80, Rows: 0}, false},
		{Size{Cols: 4097, Rows: 24}, false},
		{Size{Cols: 80, Rows: 4097}, false},
		{Size{Cols: 80, Rows: 24, Width: -1}, false},
		{Size{Cols: 80, Rows: 24, Height: 16*4096*8 + 1}, false},
	} {
		if got := tc.size.Valid(); got != tc.ok {
			t.Errorf("%+v.Valid() = %v, want %v", tc.size, got, tc.ok)
		}
	}
}

// FuzzFrames feeds arbitrary bytes to the reader and every payload decoder.
// Nothing may panic, no frame may exceed MaxPayload, and every payload that
// decodes must encode back to the same bytes.
func FuzzFrames(f *testing.F) {
	var seed bytes.Buffer
	w := NewWriter(&seed)
	_ = w.Write(KindHello, EncodeHello(Hello{Version: Version, Size: Size{Cols: 80, Rows: 24}}))
	_ = w.Write(KindNotify, EncodeNotification(Notification{Key: "k", Title: "t", Body: "b", Silent: true}))
	_ = w.Write(KindEvent, EncodeEvent(Event{Kind: EventActivated, Key: "k"}))
	_ = w.Write(KindClose, EncodeClose(Close{Reason: CloseExited, Message: "bye"}))
	_ = w.Output([]byte("\x1b[31mred\x1b[0m"))
	f.Add(seed.Bytes())
	f.Add([]byte{byte(KindResize), 4, 80, 24, 0, 0})
	f.Add([]byte{byte(KindOutput), 0xff, 0xff, 0xff, 0xff, 0x0f})
	f.Fuzz(func(t *testing.T, wire []byte) {
		r := NewReader(bytes.NewReader(wire))
		for range 64 {
			frame, err := r.Read()
			if err != nil {
				return
			}
			if len(frame.Data) > MaxPayload {
				t.Fatalf("frame of %d bytes", len(frame.Data))
			}
			p := frame.Data
			if h, err := DecodeHello(p); err == nil {
				checkCanonical(t, "hello", p, EncodeHello(h))
			}
			if s, err := DecodeSize(p); err == nil {
				checkCanonical(t, "size", p, EncodeSize(s, nil))
			}
			if e, err := DecodeEvent(p); err == nil {
				checkCanonical(t, "event", p, EncodeEvent(e))
			}
			if n, err := DecodeNotification(p); err == nil {
				checkCanonical(t, "notification", p, EncodeNotification(n))
			}
			if c, err := DecodeClose(p); err == nil {
				checkCanonical(t, "close", p, EncodeClose(c))
			}
		}
	})
}

// checkCanonical accepts a re-encoding that differs only because the input
// used a longer varint than needed; decoding the re-encoding must agree.
func checkCanonical(t *testing.T, what string, in, out []byte) {
	t.Helper()
	if len(out) > len(in) {
		t.Fatalf("%s re-encodes longer: %x -> %x", what, in, out)
	}
	if bytes.Equal(in, out) {
		return
	}
	var again []byte
	switch what {
	case "hello":
		h, err := DecodeHello(out)
		if err != nil {
			t.Fatalf("%s re-encoding does not decode: %v", what, err)
		}
		again = EncodeHello(h)
	case "size":
		s, err := DecodeSize(out)
		if err != nil {
			t.Fatalf("%s re-encoding does not decode: %v", what, err)
		}
		again = EncodeSize(s, nil)
	case "event":
		e, err := DecodeEvent(out)
		if err != nil {
			t.Fatalf("%s re-encoding does not decode: %v", what, err)
		}
		again = EncodeEvent(e)
	case "notification":
		n, err := DecodeNotification(out)
		if err != nil {
			t.Fatalf("%s re-encoding does not decode: %v", what, err)
		}
		again = EncodeNotification(n)
	case "close":
		c, err := DecodeClose(out)
		if err != nil {
			t.Fatalf("%s re-encoding does not decode: %v", what, err)
		}
		again = EncodeClose(c)
	}
	if !bytes.Equal(again, out) {
		t.Fatalf("%s is not stable: %x -> %x -> %x", what, in, out, again)
	}
}

// Colorful rows can be larger than a frame. They arrive in parts that a viewer
// puts together again, and only the first part moves what it has.
func TestLargeAheadRowsFitTheFrames(t *testing.T) {
	line := func(row int) string { return fmt.Sprint(row, ":", strings.Repeat("\x1b[0;38;2;1;2;3mx", 90)) }
	sent := Ahead{ID: "chat", Offset: 40, Content: 900, Step: 1, Serial: 7, Moved: 5}
	for _, first := range []int{10, 200} {
		var lines []string
		for row := range 60 {
			lines = append(lines, line(first+row))
		}
		sent.Rows = append(sent.Rows, AheadRows{First: first, Count: len(lines), ANSI: strings.Join(lines, "\r\n")})
	}
	parts := EncodeAhead(sent)
	if len(parts) < 2 {
		t.Fatal("the rows are not larger than a frame")
	}
	got := map[int]string{}
	for i, part := range parts {
		if len(part) > MaxPayload {
			t.Fatalf("part %d has %d bytes", i, len(part))
		}
		a, err := DecodeAhead(part)
		if err != nil || a.ID != "chat" || a.Offset != 40 || a.Serial != 7 || (a.Moved == 5) != (i == 0) {
			t.Fatalf("part %d: %+v, %v", i, a, err)
		}
		for _, run := range a.Rows {
			lines := strings.Split(run.ANSI, "\r\n")
			if len(lines) != run.Count {
				t.Fatalf("part %d has %d lines for %d rows", i, len(lines), run.Count)
			}
			for j, text := range lines {
				got[run.First+j] = text
			}
		}
	}
	if len(got) != 120 || got[10] != line(10) || got[69] != line(69) || got[259] != line(259) {
		t.Fatalf("%d rows arrived", len(got))
	}
	sent.Rows = []AheadRows{{First: 1, Count: 1, ANSI: strings.Repeat("x", MaxPayload)}}
	if parts := EncodeAhead(sent); len(parts) != 1 || len(parts[0]) > MaxPayload {
		t.Fatal("a row that fits no frame must not stop the position")
	}
}

func TestRejoiningConversationFrames(t *testing.T) {
	h := Hello{Version: Version, Size: Size{Cols: 45, Rows: 41}, Resume: true, Call: strings.Repeat("a", CallTagSize)}
	if got, err := DecodeHello(EncodeHello(h)); err != nil || got != h {
		t.Fatalf("%+v %v", got, err)
	}
	h.Call = "short"
	if _, err := DecodeHello(EncodeHello(h)); err == nil {
		t.Fatal("accepted incomplete call label")
	}
	for _, p := range [][]byte{{AudioBack}, {AudioBack, 2}, {AudioPeriod}, {AudioPeriod, 0, 0, 0, 0, 1, 1}, {AudioPeriod, 255, 255, 255, 255, 1, 1}, {AudioPeriod, 1, 0, 0, 0, 1}} {
		if _, err := DecodeAudio(p); err == nil {
			t.Fatalf("accepted %v", p)
		}
	}
	frame := make([]byte, 13+960)
	frame[0], frame[1], frame[5], frame[9], frame[10], frame[13] = AudioPeriod, 13, 5, 128, 12, 7
	if got, err := DecodeAudio(frame); err != nil || got.Delivery.Elapsed.Milliseconds() != 3200 || got.Delivery.Through != 5 || got.Delivery.Sequence != 13 || got.PCM[0] != 7 {
		t.Fatalf("bad audio period: %+v %v", got.Delivery, err)
	}
	frame[1] = 0
	if _, err := DecodeAudio(frame); err == nil {
		t.Fatal("accepted unnumbered microphone period")
	}

}

func TestAudioFramesAreChecked(t *testing.T) {
	if _, err := DecodeAudio([]byte{AudioMicrophone, 1}); err == nil {
		t.Fatal("an odd PCM length passed")
	}
	if in, err := DecodeAudio([]byte{AudioTick, 0xe0, 0x03}); err != nil || in.Samples != 480 {
		t.Fatalf("tick: %+v, %v", in, err)
	}
	if _, err := DecodeAudio([]byte{AudioTick, 0x80, 0x80, 0x01}); err == nil {
		t.Fatal("a tick over the period limit passed")
	}
	if !ValidSound([]byte{SoundOpen, SoundBoth}) || ValidSound([]byte{SoundOpen, 9}) || ValidSound([]byte{SoundPlay, 1}) {
		t.Fatal("sound frames are not checked")
	}
}
