//go:build windows

package uv

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	xwindows "github.com/charmbracelet/x/windows"
)

func TestVTInputPreservesWindowsControlChord(t *testing.T) {
	for _, test := range []struct {
		name string
		char rune
		mods uint32
		want KeyMod
	}{
		{"zero char ctrl v", 0, xwindows.LEFT_CTRL_PRESSED, ModCtrl},
		{"translated ctrl shift v", 0x16, xwindows.LEFT_CTRL_PRESSED | xwindows.SHIFT_PRESSED, ModCtrl | ModShift},
	} {
		t.Run(test.name, func(t *testing.T) {
			reader := NewTerminalReader(bytes.NewReader(nil), "dumb")
			reader.vtInput = true
			var encoded bytes.Buffer
			reader.serializeWin32InputRecords([]xwindows.InputRecord{
				win32KeyInputRecord('V', test.char, test.mods),
			}, &encoded)

			n, event := reader.Decode(encoded.Bytes())
			if n != encoded.Len() {
				t.Fatalf("decoded %d/%d bytes", n, encoded.Len())
			}
			key, ok := event.(KeyPressEvent)
			if !ok {
				t.Fatalf("event = %T, want KeyPressEvent", event)
			}
			if key.Code != 'v' || key.Mod != test.want || key.Text != "" {
				t.Fatalf("key = %+v, want code=v mod=%v without text", key, test.want)
			}
		})
	}
}

func TestVTInputConsoleText(t *testing.T) {
	for _, text := range []string{"😂", "a😂😂b", "☀️e\u0301👩‍💻!"} {
		for _, paste := range []bool{false, true} {
			reader := NewTerminalReader(bytes.NewReader(nil), "")
			reader.vtInput = true
			var encoded bytes.Buffer
			send := func(text string) {
				for _, unit := range utf16.Encode([]rune(text)) {
					press := win32KeyInputRecord(0, rune(unit), 0)
					release := press
					binary.LittleEndian.PutUint32(release.Event[:4], 0)
					// Console reads need not contain a complete pair.
					reader.serializeWin32InputRecords([]xwindows.InputRecord{press, release}, &encoded)
				}
			}
			if paste {
				send("\x1b[200~")
			}
			send(text)
			if paste {
				send("\x1b[201~")
			}
			_, events := reader.eventScanner.scanEvents(encoded.Bytes(), false)
			var typed, pasted strings.Builder
			for _, event := range events {
				switch e := event.(type) {
				case KeyPressEvent:
					typed.WriteString(e.Text)
				case PasteEvent:
					pasted.WriteString(e.Content)
				}
			}
			if (paste && (pasted.String() != text || typed.Len() != 0)) ||
				(!paste && (typed.String() != text || pasted.Len() != 0)) {
				t.Errorf("paste=%v, sent %q: typed %q, pasted %q", paste, text, typed.String(), pasted.String())
			}
		}
	}
}

// A native ConPTY can commit each unmappable UTF-16 unit on Alt release.
// Its preceding keydown has no character and must not interrupt a pair.
func TestVTInputAltReleaseText(t *testing.T) {
	const text = "e\u0301☀️👩‍💻😂😂"
	for _, withDigits := range []bool{false, true} {
		reader := NewTerminalReader(bytes.NewReader(nil), "")
		reader.vtInput = true
		var encoded bytes.Buffer
		for _, unit := range utf16.Encode([]rune(text)) {
			press := win32KeyInputRecord(xwindows.VK_MENU, 0, xwindows.LEFT_ALT_PRESSED)
			reader.serializeWin32InputRecords([]xwindows.InputRecord{press}, &encoded)
			if withDigits {
				// Server 2022 sends Alt+6 and Alt+3 before each committed
				// UTF-16 unit. Neither digit carries text of its own.
				for _, vk := range []uint16{xwindows.VK_NUMPAD6, xwindows.VK_NUMPAD3} {
					down := win32KeyInputRecord(vk, 0, xwindows.LEFT_ALT_PRESSED)
					up := down
					binary.LittleEndian.PutUint32(up.Event[:4], 0)
					reader.serializeWin32InputRecords([]xwindows.InputRecord{down, up}, &encoded)
				}
			}
			release := win32KeyInputRecord(xwindows.VK_MENU, rune(unit), 0)
			binary.LittleEndian.PutUint32(release.Event[:4], 0)
			reader.serializeWin32InputRecords([]xwindows.InputRecord{release}, &encoded)
		}
		if got := encoded.String(); got != text {
			t.Fatalf("Alt digits=%t: got %q; want %q", withDigits, got, text)
		}
	}
}

func TestVTInputTruncatedPairPreservesNextKey(t *testing.T) {
	reader := NewTerminalReader(bytes.NewReader(nil), "")
	reader.vtInput = true
	var encoded bytes.Buffer
	repeat := win32KeyInputRecord('A', 'a', 0)
	binary.LittleEndian.PutUint16(repeat.Event[4:6], 2)
	reader.serializeWin32InputRecords([]xwindows.InputRecord{
		win32KeyInputRecord(0, 0xd83d, 0), repeat,
	}, &encoded)
	if got := encoded.String(); got != "\uFFFDaa" {
		t.Fatalf("truncated pair followed by repeated key = %q", got)
	}
}

func win32KeyInputRecord(virtualKey uint16, char rune, mods uint32) xwindows.InputRecord {
	record := xwindows.InputRecord{EventType: xwindows.KEY_EVENT}
	binary.LittleEndian.PutUint32(record.Event[0:4], 1)
	binary.LittleEndian.PutUint16(record.Event[4:6], 1)
	binary.LittleEndian.PutUint16(record.Event[6:8], virtualKey)
	binary.LittleEndian.PutUint16(record.Event[10:12], uint16(char))
	binary.LittleEndian.PutUint32(record.Event[12:16], mods)
	return record
}

type testConsole struct {
	*bytes.Reader
	held bool
}

func (c testConsole) windowsKeyHeld() bool { return c.held }

func TestVTInputEscapeTimeoutOnlyForLoneConsoleEscape(t *testing.T) {
	r := NewTerminalReader(testConsole{bytes.NewReader(nil), false}, "")
	if d := r.pendingTimeout([]byte("\x1b")); d <= 0 || d > 10*time.Millisecond {
		t.Fatalf("lone console Escape waits %s", d)
	}
	if r.pendingTimeout([]byte("\x1b[")) != DefaultEscTimeout {
		t.Fatal("shortened a split CSI sequence")
	}
	r.eventScanner.paste = []byte{}
	if r.pendingTimeout([]byte("\x1b")) != DefaultEscTimeout {
		t.Fatal("shortened a split paste")
	}
	if NewTerminalReader(bytes.NewReader(nil), "").pendingTimeout([]byte("\x1b")) != DefaultEscTimeout {
		t.Fatal("shortened the timeout on a non-console stream")
	}
}

func TestVTInputEscape(t *testing.T) {
	for _, test := range []struct {
		name  string
		vk    uint16
		input string
		flags uint32
		held  bool
		want  KeyMod
	}{
		{"native", xwindows.VK_ESCAPE, "\x1b", 0, false, 0},
		{"native win", xwindows.VK_ESCAPE, "\x1b", 0, true, ModSuper},
		{"native shift", xwindows.VK_ESCAPE, "\x1b", xwindows.SHIFT_PRESSED, false, ModShift},
		{"task manager", xwindows.VK_ESCAPE, "\x1b", xwindows.LEFT_CTRL_PRESSED | xwindows.SHIFT_PRESSED, false, ModCtrl | ModShift},
		{"kitty", 0, "\x1b[27;129u", 0, false, ModNumLock},
		{"kitty win", 0, "\x1b[27;129u", 0, true, ModNumLock | ModSuper},
		{"kitty shift win", 0, "\x1b[27;2u", 0, true, ModShift | ModSuper},
	} {
		t.Run(test.name, func(t *testing.T) {
			reader := NewTerminalReader(testConsole{bytes.NewReader(nil), test.held}, "")
			reader.vtInput = true
			events := make(chan Event, 32)
			var encoded bytes.Buffer
			for _, r := range test.input {
				reader.serializeWin32InputRecords([]xwindows.InputRecord{win32KeyInputRecord(test.vk, r, test.flags)}, &encoded)
				// Simulate a split after the ESC byte. It is not a key yet.
				if test.vk == 0 && encoded.Len() == 1 && reader.sendEvents(events, encoded.Bytes(), false) != 0 {
					t.Fatal("split VT prefix was consumed")
				}
			}
			if n := reader.sendEvents(events, encoded.Bytes(), false); n != encoded.Len() || len(events) != 1 {
				t.Fatalf("complete key required a timeout or emitted extra events: consumed %d/%d, events=%d", n, encoded.Len(), len(events))
			}
			if key, ok := (<-events).(KeyPressEvent); !ok || key.Code != KeyEscape || key.Mod != test.want {
				t.Fatalf("got %+v, want Escape with modifiers %v", key, test.want)
			}
		})
	}
}

func TestWindowsKeyDoesNotRewritePaste(t *testing.T) {
	reader := NewTerminalReader(testConsole{bytes.NewReader(nil), true}, "")
	reader.vtInput = true
	const text = "left\x1b[27;129uright"
	var encoded bytes.Buffer
	for _, r := range "\x1b[200~" + text + "\x1b[201~" {
		reader.serializeWin32InputRecords([]xwindows.InputRecord{win32KeyInputRecord(0, r, 0)}, &encoded)
	}
	events := make(chan Event, 32)
	reader.sendEvents(events, encoded.Bytes(), false)
	close(events)
	for event := range events {
		if paste, ok := event.(PasteEvent); ok && paste.Content == text {
			return
		}
	}
	t.Fatal("Windows key changed the pasted VT sequence")
}
