package provider

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/image/bmp"
)

func testPNG(t testing.TB, w, h int, shade uint8) []byte {
	t.Helper()
	picture := image.NewGray(image.Rect(0, 0, w, h))
	for i := range picture.Pix {
		picture.Pix[i] = shade
	}
	var out bytes.Buffer
	if err := png.Encode(&out, picture); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func pictureMessage(data []byte) ChatMessage {
	return NewMultiPartMessage("user", []ContentPart{{Type: "text", Text: "look"},
		{Type: "image_url", ImageURL: &ImageURL{URL: "data:" + MediaMIME(data) + ";base64," + base64.StdEncoding.EncodeToString(data)}}})
}

// wirePictures reads every inline picture of a Messages request body.
func wirePictures(t testing.TB, body []byte) (pictures []image.Config, encoded []string, texts string) {
	t.Helper()
	var wire struct {
		Messages []struct{ Content json.RawMessage }
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatal(err)
	}
	for _, m := range wire.Messages {
		var blocks []struct {
			Type, Text string
			Source     struct{ Data string }
		}
		if json.Unmarshal(m.Content, &blocks) != nil {
			continue
		}
		for _, block := range blocks {
			texts += block.Text + "\n"
			if block.Type != "image" {
				continue
			}
			data, err := base64.StdEncoding.DecodeString(block.Source.Data)
			if err != nil {
				t.Fatal(err)
			}
			config, _, err := image.DecodeConfig(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			pictures, encoded = append(pictures, config), append(encoded, block.Source.Data)
		}
	}
	return pictures, encoded, texts
}

// pictureServer answers like the Messages API: check returns a refusal text.
func pictureServer(t *testing.T, check func([]image.Config, []string) string) (*Client, *[][]byte) {
	t.Helper()
	var bodies [][]byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, body)
		pictures, encoded, _ := wirePictures(t, body)
		w.Header().Set("Content-Type", "application/json")
		if refusal := check(pictures, encoded); refusal != "" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]any{"type": "invalid_request_error", "message": refusal}})
			return
		}
		_, _ = io.WriteString(w, `{"id":"m","type":"message","role":"assistant","model":"claude-test","content":[{"type":"text","text":"done"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	t.Cleanup(server.Close)
	c, err := (&Provider{StandardName: "anthropic", BaseURL: server.URL, Model: "claude-test", AccountID: t.TempDir()}).Client()
	if err != nil {
		t.Fatal(err)
	}
	return c, &bodies
}

func ask(t *testing.T, c *Client, messages ...ChatMessage) {
	t.Helper()
	answer, err := c.Complete(t.Context(), &ChatRequest{Model: "claude-test", Messages: messages, MaxOutputTokens: 100})
	if err != nil {
		t.Fatalf("the turn failed: %v", err)
	}
	if answer.Choices[0].Message.ContentString() != "done" {
		t.Fatalf("answer = %q", answer.Choices[0].Message.ContentString())
	}
}

// A long chat with screenshots of a large monitor passes 20 pictures, where
// Claude accepts at most 3000 px. No request may fail, and the pictures that
// were already sent must not change.
func TestManyLargeScreenshotsNeverFailTheTurn(t *testing.T) {
	t.Parallel() // slow alone, and independent of the other tests
	c, bodies := pictureServer(t, func(pictures []image.Config, _ []string) string {
		limit := 8000
		if len(pictures) > 20 {
			limit = 3000
		}
		for _, p := range pictures {
			if max(p.Width, p.Height) > limit {
				return "messages.0.content.1.image.source.base64.data: At least one of the image dimensions exceed max allowed size for many-image requests: 3000 pixels"
			}
		}
		return ""
	})
	var history []ChatMessage
	for i := range 22 {
		history = append(history, pictureMessage(testPNG(t, 3840, 2160, uint8(i))))
	}
	source := history[0].Content
	ask(t, c, history[:2]...)
	ask(t, c, history...)
	if len(*bodies) != 2 {
		t.Fatalf("%d requests, want 2 without a refusal", len(*bodies))
	}
	_, before, _ := wirePictures(t, (*bodies)[0])
	pictures, after, _ := wirePictures(t, (*bodies)[1])
	if len(after) != 22 || before[0] != after[0] || before[1] != after[1] {
		t.Fatal("an earlier picture changed, so the prompt cache is lost")
	}
	if p := pictures[0]; p.Width != 3000 || p.Height < 1686 || p.Height > 1688 {
		t.Fatalf("size = %dx%d, want the 16:9 screenshot at 3000 px", p.Width, p.Height)
	}
	if history[0].Content != source {
		t.Fatal("the conversation lost its original picture")
	}
}

func TestStatedPictureLimitsAreLearned(t *testing.T) {
	for _, tc := range []struct {
		name, refusal string
		over          func([]image.Config, []string) bool
	}{
		{"size", "messages.1.content.1.image.source.base64.data: At least one of the image dimensions exceed max allowed size for many-image requests: 2000 pixels",
			func(p []image.Config, _ []string) bool { return max(p[0].Width, p[0].Height) > 2000 }},
		{"bytes", "messages.0.content.1.image.source.base64: image exceeds 0.02 MB maximum: 300000 bytes > 20000 bytes",
			func(_ []image.Config, data []string) bool { return len(data[0]) > 20000 }},
		{"count", "messages: too many images and documents: 3 + 0 > 2",
			func(p []image.Config, _ []string) bool { return len(p) > 2 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, bodies := pictureServer(t, func(p []image.Config, data []string) string {
				if tc.over(p, data) {
					return tc.refusal
				}
				return ""
			})
			noise := image.NewGray(image.Rect(0, 0, 2400, 300))
			random := rand.New(rand.NewPCG(1, 2))
			for i := range noise.Pix {
				noise.Pix[i] = uint8(random.Uint32())
			}
			var data bytes.Buffer
			if err := png.Encode(&data, noise); err != nil {
				t.Fatal(err)
			}
			history := []ChatMessage{pictureMessage(data.Bytes()), pictureMessage(testPNG(t, 20, 20, 1)), pictureMessage(testPNG(t, 20, 20, 2))}
			ask(t, c, history...)
			ask(t, c, history...)
			if len(*bodies) != 3 {
				t.Fatalf("%d requests, want one refusal and two answers", len(*bodies))
			}
		})
	}
}

func TestUnreadablePictureIsLeftOutAlone(t *testing.T) {
	bad := testPNG(t, 30, 30, 9)
	for name, refusal := range map[string]string{
		"named":       "messages.0.content.1.image.source.base64.data: The image cannot be read",
		"not located": "Could not process image",
	} {
		t.Run(name, func(t *testing.T) {
			c, bodies := pictureServer(t, func(_ []image.Config, data []string) string {
				for _, encoded := range data {
					if encoded == base64.StdEncoding.EncodeToString(bad) {
						return refusal
					}
				}
				return ""
			})
			good := pictureMessage(testPNG(t, 30, 30, 1))
			history := []ChatMessage{pictureMessage(bad), good}
			if name == "not located" {
				history = []ChatMessage{good, pictureMessage(bad)}
			}
			ask(t, c, history...)
			ask(t, c, history...)
			pictures, _, text := wirePictures(t, (*bodies)[len(*bodies)-1])
			if len(*bodies) != 3 || len(pictures) != 1 || !strings.Contains(text, "could not be read") {
				t.Fatalf("requests = %d, pictures = %d, text = %q", len(*bodies), len(pictures), text)
			}
		})
	}
	// A refusal about something else must not remove a picture.
	c, bodies := pictureServer(t, func([]image.Config, []string) string { return "messages.0.content.0.text: text is too short" })
	if _, err := c.Complete(t.Context(), &ChatRequest{Model: "claude-test", MaxOutputTokens: 10, Messages: []ChatMessage{pictureMessage(bad)}}); err == nil || len(*bodies) != 1 {
		t.Fatalf("err = %v after %d requests", err, len(*bodies))
	}
}

func TestLongScreenshotIsCutIntoReadableSections(t *testing.T) {
	t.Parallel() // slow alone, and independent of the other tests
	limits := documentedPictureLimits("anthropic", "claude-test")
	parts, err := fitPicture(t.Context(), testPNG(t, 1080, 12000, 7), limits)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for i, part := range parts {
		config, _, err := image.DecodeConfig(bytes.NewReader(part.data))
		if err != nil || config.Width != 1080 || config.Height > limits.Edge {
			t.Fatalf("section %d is %dx%d: %v", i, config.Width, config.Height, err)
		}
		total += config.Height
	}
	if want := 12000 + (len(parts)-1)*sectionOverlap; len(parts) != 5 || total != want {
		t.Fatalf("%d sections cover %d px, want %d", len(parts), total, want)
	}
	for _, size := range [][2]int{{100, 90000}, {40000, 60}, {3100, 3000}, {2900, 40000}} {
		bounds := image.Rect(0, 0, size[0], size[1])
		areas := pictureSections(bounds, limits)
		covered := image.Rectangle{}
		for _, area := range areas {
			covered = covered.Union(area)
		}
		if len(areas) > maxSections || covered != bounds {
			t.Errorf("%v: %d sections cover %v", size, len(areas), covered)
		}
	}
}

func TestPicturesAreConvertedAndTurnedUpright(t *testing.T) {
	t.Parallel() // slow alone, and independent of the other tests
	limits := documentedPictureLimits("anthropic", "claude-test")
	var data bytes.Buffer
	if err := bmp.Encode(&data, image.NewRGBA(image.Rect(0, 0, 40, 20))); err != nil {
		t.Fatal(err)
	}
	parts, err := fitPicture(t.Context(), data.Bytes(), limits)
	if err != nil || len(parts) != 1 || parts[0].mime != "image/png" || MediaMIME(parts[0].data) != "image/png" {
		t.Fatalf("bitmap: %d parts, %v", len(parts), err)
	}
	// A phone stores a portrait photo sideways, with its top on the right
	// (orientation 8) or on the left (orientation 6).
	for turn, topLeft := range map[byte]image.Point{3: {3999, 2999}, 6: {0, 2999}, 8: {3999, 0}} {
		photo := image.NewRGBA(image.Rect(0, 0, 4000, 3000))
		for i := range photo.Pix {
			photo.Pix[i] = 255
		}
		for y := range 400 { // mark the corner that is upper left after the turn
			for x := range 400 {
				photo.SetRGBA(abs(topLeft.X-x), abs(topLeft.Y-y), color.RGBA{A: 255})
			}
		}
		data.Reset()
		if err := jpeg.Encode(&data, photo, nil); err != nil {
			t.Fatal(err)
		}
		exif := []byte{0xff, 0xe1, 0, 34, 'E', 'x', 'i', 'f', 0, 0, 'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1, 1, 0x12, 0, 3, 0, 0, 0, 1, 0, turn, 0, 0, 0, 0, 0, 0}
		sideways := append(append([]byte{0xff, 0xd8}, exif...), data.Bytes()[2:]...)
		parts, err := fitPicture(t.Context(), sideways, limits)
		if err != nil || len(parts) != 1 || parts[0].mime != "image/jpeg" {
			t.Fatalf("photo: %d parts, %v", len(parts), err)
		}
		picture, err := jpeg.Decode(bytes.NewReader(parts[0].data))
		if err != nil {
			t.Fatal(err)
		}
		if portrait := picture.Bounds().Dy() > picture.Bounds().Dx(); portrait != (turn >= 5) {
			t.Errorf("orientation %d gives %v", turn, picture.Bounds())
		}
		corner, _, _, _ := picture.At(50, 50).RGBA()
		middle, _, _, _ := picture.At(1000, 1000).RGBA()
		if corner > 0x2000 || middle < 0xe000 {
			t.Errorf("orientation %d puts the corner in the wrong place", turn)
		}
	}
}

func abs(n int) int { return max(n, -n) }

func BenchmarkPictureHistory(b *testing.B) {
	c, err := (&Provider{StandardName: "anthropic", BaseURL: "https://example.invalid", Model: "claude-test"}).Client()
	if err != nil {
		b.Fatal(err)
	}
	var history []ChatMessage
	for i := range 50 {
		history = append(history, pictureMessage(testPNG(b, 3840, 2160, uint8(i))))
	}
	req := &ChatRequest{Model: "claude-test", Messages: history}
	c.compatibleRequest(b.Context(), req)
	for b.Loop() {
		c.compatibleRequest(b.Context(), req)
	}
}

// A phone photo in a new format must reach a provider that does not take it.
func TestModernPictureIsConverted(t *testing.T) {
	t.Parallel() // slow alone, and independent of the other tests
	bin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg is not installed")
	}
	path := filepath.Join(t.TempDir(), "photo.avif")
	if out, err := exec.Command(bin, "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=4000x3000:rate=1", "-frames:v", "1",
		"-c:v", "libaom-av1", "-cpu-used", "8", "-still-picture", "1", path).CombinedOutput(); err != nil {
		t.Skipf("FFmpeg cannot write AVIF: %s", out)
	}
	data, err := os.ReadFile(path)
	if err != nil || MediaMIME(data) != "image/avif" {
		t.Fatalf("fixture is %q: %v", MediaMIME(data), err)
	}
	parts, err := fitPicture(t.Context(), data, documentedPictureLimits("anthropic", "claude-test"))
	if err != nil || len(parts) != 1 || parts[0].mime != "image/png" {
		t.Fatalf("%d parts, %v", len(parts), err)
	}
	if config, _, err := image.DecodeConfig(bytes.NewReader(parts[0].data)); err != nil || config.Width != 3000 || config.Height != 2250 {
		t.Fatalf("%dx%d, %v", config.Width, config.Height, err)
	}
	if parts, err = fitPicture(t.Context(), data, documentedPictureLimits("gemini", "gemini-test")); err != nil || len(parts) != 0 {
		t.Fatalf("Gemini takes AVIF itself: %d parts, %v", len(parts), err)
	}
}
