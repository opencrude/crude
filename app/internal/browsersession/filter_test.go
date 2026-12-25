package browsersession

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"image"
	"image/jpeg"
	"reflect"
	"strings"
	"testing"
)

// recorder is a display that keeps everything the filter hands it, in order.
type recorder struct {
	text    []byte
	replies []string
	changes []GraphicsChange
	copies  []string
	drops   []string
	// order lists what arrived: "t" for terminal bytes, "r", "g" and "c".
	order []string
}

func (r *recorder) Terminal(p []byte) {
	r.text = append(r.text, p...)
	r.order = append(r.order, "t:"+string(p))
}
func (r *recorder) Reply(p []byte) {
	r.replies = append(r.replies, string(p))
	r.order = append(r.order, "r")
}
func (r *recorder) Graphics(c GraphicsChange) {
	r.changes = append(r.changes, c)
	r.order = append(r.order, "g")
}
func (r *recorder) Clipboard(text string) {
	r.copies = append(r.copies, text)
	r.order = append(r.order, "c")
}
func (r *recorder) Drop(fields string) { r.drops = append(r.drops, fields) }

func TestFileDropCommandsStayOutOfTerminal(t *testing.T) {
	input := "before\x1b]72;t=r:x=1:y=2:p=0:i=3\x1b\\after\x1b]72;t=r:o=0:i=3\a"
	r := feed(input, everyByte(input), geometry{})
	if string(r.text) != "beforeafter" || !reflect.DeepEqual(r.drops, []string{"t=r:x=1:y=2:p=0:i=3", "t=r:o=0:i=3"}) || len(r.copies) != 0 {
		t.Fatalf("drop output: %+v", r)
	}
}

// feed runs input through a new filter, split at every split point.
func feed(input string, splits []int, g geometry) *recorder {
	r := &recorder{}
	f := newOutputFilter(r)
	f.setGeometry(g)
	last := 0
	for _, at := range splits {
		f.write([]byte(input[last:at]))
		last = at
	}
	f.write([]byte(input[last:]))
	return r
}

func everyByte(s string) []int {
	splits := make([]int, 0, len(s))
	for i := 1; i < len(s); i++ {
		splits = append(splits, i)
	}
	return splits
}

func tinyPNG(width, height uint32) []byte {
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR")
	png = binary.BigEndian.AppendUint32(png, width)
	png = binary.BigEndian.AppendUint32(png, height)
	return append(png, 8, 6, 0, 0, 0, 0, 0, 0, 0)
}

func apc(control string, payload []byte) string {
	if payload == nil {
		return "\x1b_G" + control + "\x1b\\"
	}
	return "\x1b_G" + control + ";" + base64.StdEncoding.EncodeToString(payload) + "\x1b\\"
}

// Every sequence that the filter does not own reaches the terminal byte for
// byte, however the output is split.
func TestFilterPassesOtherSequencesUnchanged(t *testing.T) {
	input := strings.Join([]string{
		"plain text, ünïcödé and \t tabs\r\n",
		"\x1b[1;31mred\x1b[0m",
		"\x1b]8;;https://example.com\x1b\\link\x1b]8;;\x1b\\",
		"\x1b]0;title\x07",
		"\x1b]5;not a clipboard\x07",
		"\x1b]521;also not\x07",
		"\x1b_Xan application string\x1b\\",
		"\x1bP1$r0m\x1b\\",
		"\x1b[?2026h\x1b[?2026l",
		"\x1b[14t\x1b[18t", // no geometry yet: the terminal answers
		"\x1b\x1b[2J",
		"\x1b7\x1b8\x1b(B",
		"\x1b[" + strings.Repeat("1;", 40) + "m", // longer than a CSI may be
		"\x1b]2;cut \x1b[3m",                     // ESC ends the OSC and starts a CSI
	}, "")
	for name, splits := range map[string][]int{"whole": nil, "every byte": everyByte(input)} {
		r := feed(input, splits, geometry{})
		if string(r.text) != input {
			t.Errorf("%s: terminal got\n%q\nwant\n%q", name, r.text, input)
		}
		if len(r.replies)+len(r.changes)+len(r.copies) != 0 {
			t.Errorf("%s: filter took out %v %v %v", name, r.replies, r.changes, r.copies)
		}
	}
}

func TestFilterShowsKittyImagesInOrder(t *testing.T) {
	input := "before" + apc("a=T,f=100,i=7,U=1,c=4,r=2", tinyPNG(20, 10)) + "after"
	for name, splits := range map[string][]int{"whole": nil, "every byte": everyByte(input)} {
		r := feed(input, splits, geometry{})
		if string(r.text) != "beforeafter" {
			t.Fatalf("%s: terminal got %q", name, r.text)
		}
		if len(r.changes) != 2 || r.changes[0].Kind != ChangeImage || r.changes[1].Kind != ChangePlace {
			t.Fatalf("%s: changes %+v", name, r.changes)
		}
		image, place := r.changes[0], r.changes[1]
		if image.ID != 7 || image.Format != "file" || image.Width != 20 || image.Height != 10 {
			t.Fatalf("%s: image %+v", name, image)
		}
		if place.ID != 7 || place.Cols != 4 || place.Rows != 2 {
			t.Fatalf("%s: placement %+v", name, place)
		}
		if !reflect.DeepEqual(r.replies, []string{"\x1b_Gi=7;OK\x1b\\"}) {
			t.Fatalf("%s: replies %q", name, r.replies)
		}
		// The text before the image is drawn before the image arrives.
		var drawn string
		for _, item := range r.order {
			if item == "g" {
				break
			}
			drawn += strings.TrimPrefix(item, "t:")
		}
		if drawn != "before" {
			t.Fatalf("%s: order %q", name, r.order)
		}
	}
}

func TestFilterJoinsChunkedImage(t *testing.T) {
	data := base64.StdEncoding.EncodeToString(tinyPNG(3, 4))
	input := "\x1b_Ga=t,f=100,i=9,m=1;" + data[:8] + "\x1b\\" +
		"between" +
		"\x1b_Gm=1;" + data[8:20] + "\x1b\\" +
		"\x1b_Gm=0;" + data[20:] + "\x1b\\"
	r := feed(input, everyByte(input), geometry{})
	if string(r.text) != "between" || len(r.changes) != 1 || r.changes[0].Width != 3 || r.changes[0].Height != 4 {
		t.Fatalf("text %q, changes %+v", r.text, r.changes)
	}
	if !reflect.DeepEqual(r.replies, []string{"\x1b_Gi=9;OK\x1b\\"}) {
		t.Fatalf("replies %q", r.replies)
	}
}

func TestFilterCopiesToClipboard(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte("copied ✓"))
	input := "a\x1b]52;c;" + encoded + "\x07b" +
		"\x1b]52;p;" + encoded + "\x1b\\c" +
		"\x1b]52;c;?\x07d" + // a query: never answered
		"\x1b]52;c;!!!\x07e" + // bad base64: nothing copied
		"\x1b]52;nosemicolon\x07f"
	r := feed(input, everyByte(input), geometry{})
	if string(r.text) != "abcdef" {
		t.Fatalf("terminal got %q", r.text)
	}
	if !reflect.DeepEqual(r.copies, []string{"copied ✓", "copied ✓"}) {
		t.Fatalf("copies %q", r.copies)
	}
	if len(r.replies) != 0 {
		t.Fatalf("replies %q", r.replies)
	}
}

func TestFilterDropsOversizedSequences(t *testing.T) {
	huge := strings.Repeat("A", maxGraphicsCommand+10)
	input := "x\x1b_Ga=t,i=1;" + huge + "\x1b\\y" +
		"\x1b]52;c;" + strings.Repeat("A", maxClipboard+10) + "\x07z"
	r := feed(input, nil, geometry{})
	if string(r.text) != "xyz" || len(r.changes) != 0 || len(r.copies) != 0 {
		t.Fatalf("text %q, changes %d, copies %d", r.text, len(r.changes), len(r.copies))
	}
}

func TestFilterAnswersSizeQueriesFromThePage(t *testing.T) {
	g := geometry{cols: 100, rows: 40, cellWidth: 9, cellHeight: 18}
	input := "\x1b[14t\x1b[16t\x1b[18t\x1b[19t"
	r := feed(input, everyByte(input), g)
	want := []string{"\x1b[4;720;900t", "\x1b[6;18;9t", "\x1b[8;40;100t"}
	if !reflect.DeepEqual(r.replies, want) || string(r.text) != "\x1b[19t" {
		t.Fatalf("replies %q, text %q", r.replies, r.text)
	}
	// Without pixel sizes only the cell report is answered.
	r = feed(input, nil, geometry{cols: 100, rows: 40})
	if !reflect.DeepEqual(r.replies, want[2:]) || string(r.text) != "\x1b[14t\x1b[16t\x1b[19t" {
		t.Fatalf("no pixels: replies %q, text %q", r.replies, r.text)
	}
}

// An ESC inside a control sequence cancels it. The sequence that the ESC
// starts must still be filtered, or a graphics command would reach the
// terminal as text.
func TestFilterEscapeCancelsControlSequence(t *testing.T) {
	input := "\x1b[1" + apc("a=d,d=A", nil) + "\x1b]2;t" + apc("a=d,d=a", nil) + "x"
	r := feed(input, everyByte(input), geometry{})
	if string(r.text) != "\x1b[1\x1b]2;tx" {
		t.Fatalf("terminal got %q", r.text)
	}
	if len(r.changes) != 2 || r.changes[0].Kind != ChangeDelete || r.changes[0].KeepImage ||
		!r.changes[1].KeepImage {
		t.Fatalf("changes %+v", r.changes)
	}
}

func TestFilterUnfinishedStringIsLostAtNextEscape(t *testing.T) {
	input := "\x1b_Ga=t,i=1;AAAA\x1b[31mred"
	r := feed(input, nil, geometry{})
	if string(r.text) != "\x1b[31mred" || len(r.changes) != 0 {
		t.Fatalf("text %q, changes %+v", r.text, r.changes)
	}
}

func run1(d *imageDecoder, command string) ([]GraphicsChange, string) {
	changes, reply := d.run([]byte(command))
	return changes, string(reply)
}

func TestGraphicsFormats(t *testing.T) {
	d := newImageDecoder()
	rgb := []byte{1, 2, 3, 4, 5, 6}
	changes, reply := run1(&d, "a=t,f=24,s=2,v=1,i=1;"+base64.StdEncoding.EncodeToString(rgb))
	if reply != "\x1b_Gi=1;OK\x1b\\" || len(changes) != 1 || !bytes.Equal(changes[0].Data, []byte{1, 2, 3, 255, 4, 5, 6, 255}) {
		t.Fatalf("rgb: %+v %q", changes, reply)
	}
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	_, _ = zw.Write(bytes.Repeat([]byte{9, 8, 7, 6}, 4))
	_ = zw.Close()
	changes, reply = run1(&d, "a=t,f=32,o=z,s=2,v=2,i=2;"+base64.StdEncoding.EncodeToString(z.Bytes()))
	if reply != "\x1b_Gi=2;OK\x1b\\" || len(changes) != 1 || changes[0].Format != "rgba" || len(changes[0].Data) != 16 {
		t.Fatalf("zlib rgba: %+v %q", changes, reply)
	}
	// Some programs leave out the base64 padding.
	raw := strings.TrimRight(base64.StdEncoding.EncodeToString(tinyPNG(1, 1)), "=")
	if _, reply = run1(&d, "a=t,f=100,i=3;"+raw); reply != "\x1b_Gi=3;OK\x1b\\" {
		t.Fatalf("unpadded: %q", reply)
	}
	for command, want := range map[string]string{
		"a=t,f=24,s=2,v=2,i=4;" + base64.StdEncoding.EncodeToString(rgb):       "ENODATA",
		"a=t,f=32,s=0,v=1,i=4;AAAA":                                            "EINVAL:bad image size",
		"a=t,f=100,i=4;" + base64.StdEncoding.EncodeToString([]byte("GIF89a")): "ENODATA",
		"a=t,f=99,i=4;AAAA":             "EINVAL:unknown format",
		"a=t,t=f,i=4;L3RtcC94":          "EINVAL:only direct",
		"a=t,o=x,i=4;AAAA":              "EINVAL:unknown compression",
		"a=t,o=z,f=32,s=1,v=1,i=4;AAAA": "EINVAL:bad zlib",
		"a=t,f=100,i=4;!!!!":            "EINVAL:bad base64",
		"a=t,i=4,I=5;AAAA":              "EINVAL:both id and number",
		"a=t,i=-4;AAAA":                 "",
		"a=x,i=4":                       "EINVAL:unsupported action",
	} {
		_, reply := run1(&d, command)
		if want == "" {
			if reply != "" {
				t.Errorf("%s: answered %q to an id it cannot name", command, reply)
			}
			continue
		}
		if !strings.Contains(reply, ";"+want) {
			t.Errorf("%s: reply %q, want %s", command, reply, want)
		}
	}
}

func TestGraphicsNumbersPlacementsAndDeletes(t *testing.T) {
	d := newImageDecoder()
	png := base64.StdEncoding.EncodeToString(tinyPNG(8, 8))
	changes, reply := run1(&d, "a=t,f=100,I=42;"+png)
	if len(changes) != 1 {
		t.Fatalf("numbered image: %+v", changes)
	}
	id := changes[0].ID
	if id == 0 || reply != fmt.Sprintf("\x1b_Gi=%d,I=42;OK\x1b\\", id) {
		t.Fatalf("numbered reply %q for id %d", reply, id)
	}
	// Placing by number reaches the image that the terminal chose an id for.
	changes, reply = run1(&d, "a=p,I=42,U=1,c=3,r=2,p=5")
	if len(changes) != 1 || changes[0].ID != id || changes[0].Placement != 5 || reply != "\x1b_GI=42,p=5;OK\x1b\\" {
		t.Fatalf("place by number: %+v %q", changes, reply)
	}
	if _, reply = run1(&d, "a=p,I=42,c=3,r=2"); !strings.Contains(reply, "ENOTSUPPORTED") {
		t.Fatalf("placement outside placeholder cells: %q", reply)
	}
	if _, reply = run1(&d, "a=p,i=99,U=1"); !strings.Contains(reply, "ENOENT") {
		t.Fatalf("unknown image: %q", reply)
	}
	if _, reply = run1(&d, "a=p,I=42,U=1,c=-1"); !strings.Contains(reply, "EINVAL:bad placement") {
		t.Fatalf("negative cells: %q", reply)
	}
	// Quiet 1 drops OK answers, quiet 2 drops errors too.
	if _, reply = run1(&d, "a=p,I=42,U=1,q=1"); reply != "" {
		t.Fatalf("quiet OK: %q", reply)
	}
	if _, reply = run1(&d, "a=p,i=99,U=1,q=1"); reply == "" {
		t.Fatal("quiet 1 dropped an error")
	}
	if _, reply = run1(&d, "a=p,i=99,U=1,q=2"); reply != "" {
		t.Fatalf("quiet 2: %q", reply)
	}
	// A query checks the image and stores nothing.
	if changes, reply = run1(&d, "a=q,f=100,i=31;"+png); len(changes) != 0 || reply != "\x1b_Gi=31;OK\x1b\\" {
		t.Fatalf("query: %+v %q", changes, reply)
	}
	if _, reply = run1(&d, "a=p,i=31,U=1"); !strings.Contains(reply, "ENOENT") {
		t.Fatalf("query stored the image: %q", reply)
	}

	changes, _ = run1(&d, "a=d,d=n,I=42")
	if len(changes) != 1 || changes[0].ID != id || !changes[0].KeepImage {
		t.Fatalf("delete placements by number: %+v", changes)
	}
	changes, _ = run1(&d, "a=d,d=I,i="+fmt.Sprint(id))
	if len(changes) != 1 || changes[0].KeepImage {
		t.Fatalf("delete image: %+v", changes)
	}
	if _, reply = run1(&d, "a=p,I=42,U=1"); !strings.Contains(reply, "ENOENT") {
		t.Fatalf("deleted image still placed: %q", reply)
	}
	if changes, _ = run1(&d, "a=d,d=x,x=1,y=1"); len(changes) != 0 {
		t.Fatalf("delete by cell touched virtual placements: %+v", changes)
	}
	if changes, _ = run1(&d, "a=d"); len(changes) != 1 || !changes[0].KeepImage || changes[0].ID != 0 {
		t.Fatalf("delete all placements: %+v", changes)
	}
}

func TestGraphicsNumbersFollowStoredImages(t *testing.T) {
	d := newImageDecoder()
	stored, reply := run1(&d, "a=t,f=24,s=1,v=1,I=42;AQID")
	if len(stored) != 1 {
		t.Fatal(reply)
	}
	if _, reply := run1(&d, "a=t,f=24,s=1,v=1,I=42;!"); !strings.Contains(reply, "EINVAL") {
		t.Fatal(reply)
	}
	if changes, reply := run1(&d, "a=p,I=42,U=1"); len(changes) != 1 || changes[0].ID != stored[0].ID {
		t.Errorf("failed upload displaced a live image: %+v %q", changes, reply)
	}
	for i := range maxImages * 2 {
		number := i + 100
		images, reply := run1(&d, fmt.Sprintf("a=t,f=24,s=1,v=1,I=%d;AQID", number))
		if len(images) != 1 {
			t.Fatal(reply)
		}
		if i%2 == 0 {
			run1(&d, fmt.Sprintf("a=d,d=N,I=%d", number))
		} else {
			run1(&d, fmt.Sprintf("a=d,d=I,i=%d", images[0].ID))
		}
	}
	if len(d.images) != 1 || len(d.numbers) != 1 {
		t.Errorf("after churn: %d images, %d numbers", len(d.images), len(d.numbers))
	}
}

func TestGraphicsLimits(t *testing.T) {
	d := newImageDecoder()
	png := base64.StdEncoding.EncodeToString(tinyPNG(1, 1))
	for i := range maxImages {
		if _, reply := run1(&d, fmt.Sprintf("a=t,f=100,i=%d;%s", i+1, png)); !strings.HasSuffix(reply, ";OK\x1b\\") {
			t.Fatalf("image %d: %q", i+1, reply)
		}
	}
	if _, reply := run1(&d, fmt.Sprintf("a=t,f=100,i=%d;%s", maxImages+1, png)); !strings.Contains(reply, "ENOSPC") {
		t.Fatalf("image over the limit: %q", reply)
	}
	if _, reply := run1(&d, "a=t,f=100,I=1;"+png); !strings.Contains(reply, "ENOSPC") || len(d.numbers) != 0 {
		t.Errorf("over-limit image: %q, retained %d numbers", reply, len(d.numbers))
	}
	// Replacing a known image is not a new one.
	if _, reply := run1(&d, "a=t,f=100,i=1;"+png); !strings.HasSuffix(reply, ";OK\x1b\\") {
		t.Fatalf("replace at the limit: %q", reply)
	}
	run1(&d, "a=d,d=A")
	if _, reply := run1(&d, fmt.Sprintf("a=t,f=100,i=%d;%s", maxImages+1, png)); !strings.HasSuffix(reply, ";OK\x1b\\") {
		t.Fatalf("after delete all: %q", reply)
	}

	// An upload that grows past the bound fails once, at its last chunk.
	d = newImageDecoder()
	chunk := strings.Repeat("A", 4096)
	if _, reply := run1(&d, "a=t,f=100,i=5,m=1;"+chunk); reply != "" {
		t.Fatalf("first chunk answered: %q", reply)
	}
	for range maxUploadBytes / len(chunk) {
		run1(&d, "m=1;"+chunk)
	}
	if _, reply := run1(&d, "m=0;"+chunk); !strings.Contains(reply, "EFBIG") {
		t.Fatalf("oversized upload: %q", reply)
	}
	if d.pending != nil {
		t.Fatal("finished upload stayed pending")
	}
}

func TestPNGSize(t *testing.T) {
	for _, tc := range []struct {
		data []byte
		ok   bool
	}{
		{tinyPNG(1, 1), true},
		{tinyPNG(maxImageSide, maxImageSide), true},
		{tinyPNG(0, 1), false},
		{tinyPNG(maxImageSide+1, 1), false},
		{tinyPNG(1, 1)[:23], false},
		{append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIDAT"), make([]byte, 13)...), false},
	} {
		if _, _, ok := pngSize(tc.data); ok != tc.ok {
			t.Errorf("pngSize(%x) ok = %v, want %v", tc.data, ok, tc.ok)
		}
	}
}

// FuzzOutputFilter checks the filter on any output: it never panics, the
// way output is split into frames changes nothing, and output without ESC
// passes through unchanged.
func FuzzOutputFilter(f *testing.F) {
	f.Add([]byte("hello \x1b[31mworld\x1b[0m"), uint8(3))
	f.Add([]byte(apc("a=T,f=100,i=7,U=1,c=4,r=2", tinyPNG(20, 10))), uint8(5))
	f.Add([]byte("\x1b]52;c;aGVsbG8=\x07\x1b[18t\x1b[14t"), uint8(1))
	f.Add([]byte("\x1b_Ga=t,f=24,s=1,v=1,m=1;AQID\x1b\\\x1b_Gm=0;\x1b\\"), uint8(7))
	f.Add([]byte("\x1b[1\x1b_Ga=d\x1b\\\x1b]2;x\x1b\\"), uint8(2))
	f.Add([]byte(apc("a=t,I=42,f=24,s=1,v=1", []byte{1, 2, 3})+apc("a=p,I=42,U=1", nil)+apc("a=d,d=N,I=42", nil)), uint8(1))
	f.Fuzz(func(t *testing.T, input []byte, step uint8) {
		if len(input) > 1<<16 {
			return
		}
		g := geometry{cols: 80, rows: 24, cellWidth: 8, cellHeight: 16}
		whole := feed(string(input), nil, g)
		var splits []int
		for at := 1 + int(step%13); at < len(input); at += 1 + int(step%13) {
			splits = append(splits, at)
		}
		split := feed(string(input), splits, g)
		if !bytes.Equal(whole.text, split.text) || !reflect.DeepEqual(whole.replies, split.replies) ||
			!reflect.DeepEqual(whole.copies, split.copies) || !reflect.DeepEqual(whole.drops, split.drops) || !reflect.DeepEqual(whole.changes, split.changes) {
			t.Fatalf("splitting changed the result:\nwhole %q %q %q %d\nsplit %q %q %q %d",
				whole.text, whole.replies, whole.copies, len(whole.changes),
				split.text, split.replies, split.copies, len(split.changes))
		}
		if !bytes.ContainsRune(input, 0x1b) && !bytes.Equal(whole.text, input) {
			t.Fatalf("plain output changed: %q -> %q", input, whole.text)
		}
		if len(whole.text) > len(input) {
			t.Fatalf("filter added bytes: %d -> %d", len(input), len(whole.text))
		}
	})
}

// The image viewer of a shell in the browser sends a photo as it is: the page
// decodes it. The stream can end anywhere inside the picture.
func TestPhotoFilesReachThePage(t *testing.T) {
	var photo bytes.Buffer
	if err := jpeg.Encode(&photo, image.NewGray(image.Rect(0, 0, 640, 480)), nil); err != nil {
		t.Fatal(err)
	}
	data := base64.StdEncoding.EncodeToString(photo.Bytes())
	half := len(data) / 8 * 4
	stream := "before\x1b_Ga=t,f=100,i=9,q=2,m=1;" + data[:half] + "\x1b\\\x1b_Gm=0;" + data[half:] + "\x1b\\after"
	for _, step := range []int{1, 7, 1000, len(stream)} {
		d := &recorder{}
		f := newOutputFilter(d)
		for rest := stream; rest != ""; {
			n := min(step, len(rest))
			f.write([]byte(rest[:n]))
			rest = rest[n:]
		}
		if string(d.text) != "beforeafter" || len(d.changes) != 1 {
			t.Fatalf("steps of %d: text %q and %d pictures", step, d.text, len(d.changes))
		}
		if g := d.changes[0]; g.Format != "file" || g.Width != 640 || g.Height != 480 || !bytes.Equal(g.Data, photo.Bytes()) {
			t.Fatalf("steps of %d: %s of %d by %d", step, g.Format, g.Width, g.Height)
		}
	}
}
