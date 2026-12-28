package markdownlive

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

// everyDrawing holds each part of a document that Crude draws as a picture.
const everyDrawing = "# Heading one\n\n## Heading two\n\n###### Heading six\n\n<h2>Heading in HTML</h2>\n\n" +
	"Inline $\\alpha + \\beta$ ends.\n\n$$\n\\frac{\\pi}{7}\n$$\n\n```math\n\\sqrt{x}\n```\n\n" +
	"```mermaid\ngraph TD; Start-->Finish\n```\n\n```typst\n#table[cell]\n```\n\n" +
	"![A red fox](fox.png)\n\nText with ![a small cat](cat.png) inside.\n\n<p align=\"center\"><img src=\"dog.png\" alt=\"A brown dog\"></p>\n\n" +
	"| Name | Value |\n|---|---|\n| left | right |\n\n<details><summary>More facts</summary>\n\nThe last words.\n\n</details>\n"

// everyWord is what a person must still read when nothing can be drawn.
var everyWord = []string{"# Heading one", "## Heading two", "###### Heading six", "## Heading in HTML", "x", "graph TD; Start-->Finish",
	"#table[cell]", "A red fox", "a small cat", "A brown dog", "left", "right", "More facts", "The last words."}

// brokenPictures is a terminal that draws pictures, with engines that fail.
// stuck engines answer only when their time is over.
type brokenPictures struct{ stuck bool }

func (brokenPictures) Graphics() ui.ImageGraphics {
	return ui.ImageGraphics{Protocol: tea.ImageKitty, CellWidth: 10, CellHeight: 20}
}

func (b brokenPictures) fail(ctx context.Context) error {
	if b.stuck {
		<-ctx.Done()
		return ctx.Err()
	}
	return errors.New("the engine failed")
}

func (b brokenPictures) Image(ctx context.Context, _ string, _, _ int) (*ui.Picture, error) {
	return nil, b.fail(ctx)
}

func (b brokenPictures) Math(ctx context.Context, _ string, _ bool, _, _ int) (*ui.Picture, int, error) {
	return nil, 0, b.fail(ctx)
}

func (b brokenPictures) Mermaid(ctx context.Context, _ string, _, _ int) (*ui.Picture, error) {
	return nil, b.fail(ctx)
}

func (b brokenPictures) Typst(ctx context.Context, _, _ string, _ bool, _, _ int) (*ui.Picture, int, error) {
	return nil, 0, b.fail(ctx)
}

// A part that Crude cannot draw is text, never a gap. tmux once claimed that
// the terminal draws pictures, and the headings of a reply were empty rows.
func TestEveryDrawingHasReadableText(t *testing.T) {
	check := func(t *testing.T, rows []string, words []string) {
		t.Helper()
		all, blank := strings.Join(rows, "\n"), 0
		for _, word := range words {
			if !strings.Contains(all, word) {
				t.Errorf("%q is not readable", word)
			}
		}
		for _, row := range rows {
			if blank++; strings.TrimSpace(row) != "" {
				blank = 0
			}
			if blank > 2 {
				t.Errorf("there is a gap of %d rows", blank)
				break
			}
		}
		if t.Failed() {
			t.Logf("\n%s", all)
		}
	}
	read := func(pictures *ReadPictures) ([]string, bool) {
		rows, _, pending := Reader{Pictures: pictures}.ReadRows(everyDrawing, 70)
		var lines []string
		for _, r := range rows {
			line := ""
			for _, run := range r.Runs {
				line += run.Text
			}
			lines = append(lines, line)
		}
		return lines, pending
	}
	symbols := append([]string{"α + β", "π"}, everyWord...)
	source := append([]string{`\alpha + \beta`, `\frac{\pi}{7}`}, everyWord[4:]...) // large headings are drawn here

	t.Run("a terminal without pictures", func(t *testing.T) {
		v, _ := testView(t, everyDrawing, 74, 90)
		defer v.Close()
		check(t, screen(v), symbols)
		msgs := make(chan tea.Msg, 64)
		v.pics.deliver = func(m tea.Msg) { msgs <- m }
		v.SetPictures(textTerminal{})
		settle(t, v, msgs)
		check(t, screen(v), symbols)

		lines, _ := read(nil)
		check(t, lines, symbols)
	})
	for _, stuck := range []bool{false, true} {
		t.Run(map[bool]string{false: "engines that fail", true: "engines that never answer"}[stuck], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ready := make(chan struct{}, 64)
				pictures := NewReadPictures(brokenPictures{stuck: stuck}, "", true, func() { ready <- struct{}{} })
				defer pictures.Close()
				lines, pending := read(pictures)
				if stuck {
					// The text does not wait for the engine to give up.
					time.Sleep(drawPatience)
					synctest.Wait()
					if len(ready) == 0 {
						t.Fatal("nothing asks for the text of a slow drawing")
					}
					lines, pending = read(pictures)
					if !pending {
						t.Fatal("a slow drawing was given up")
					}
					check(t, lines, source)
				}
				for pending {
					<-ready
					lines, pending = read(pictures)
				}
				check(t, lines, source)
			})
		})
	}
}

// A slow drawing in the editor shows its text, and its picture still arrives.
func TestSlowDrawingShowsItsTextThenItsPicture(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const src = "```mermaid\ngraph TD; Start-->Finish\n```\n\n![A red fox](fox.png)\n\nend"
		v, ed := testView(t, src, 62, 40)
		defer v.Close()
		msgs := make(chan tea.Msg, 64)
		v.pics.deliver = func(m tea.Msg) { msgs <- m }
		v.SetPictures(slowPictures{fakePictures{graphics: true}})
		ed.PlaceCaret(len(src), false)
		wait := func(d time.Duration) string {
			time.Sleep(d)
			synctest.Wait()
			for len(msgs) > 0 {
				v.Apply((<-msgs).(PictureMsg))
			}
			return strings.Join(screen(v), "\n")
		}
		if all := wait(0); strings.Contains(all, "Start-->Finish") || !v.NeedsFrame() {
			t.Fatalf("a drawing starts with its loading block:\n%s", all)
		}
		if all := wait(drawPatience); !strings.Contains(all, "Start-->Finish") || !strings.Contains(all, "A red fox") || v.NeedsFrame() || !v.PicturesPending() {
			t.Fatalf("a slow drawing hides its text:\n%s", all)
		}
		if all := wait(20 * time.Second); strings.Contains(all, "Start-->Finish") || v.PicturesPending() {
			t.Fatalf("the picture did not replace the text:\n%s", all)
		}
	})
}

// slowPictures draws everything after ten seconds.
type slowPictures struct{ fakePictures }

func (p slowPictures) Image(ctx context.Context, destination string, cols, rows int) (*ui.Picture, error) {
	time.Sleep(10 * time.Second)
	return p.fakePictures.Image(ctx, destination, cols, rows)
}

func (p slowPictures) Mermaid(ctx context.Context, source string, cols, rows int) (*ui.Picture, error) {
	time.Sleep(10 * time.Second)
	return p.fakePictures.Mermaid(ctx, source, cols, rows)
}

// textTerminal can read every file but has no way to draw it.
type textTerminal struct{ brokenPictures }

func (textTerminal) Graphics() ui.ImageGraphics { return ui.ImageGraphics{} }
