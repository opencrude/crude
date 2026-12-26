package shellchat_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"

	"crude/tui/chatprojection"
	"crude/tui/rendering"
	"crude/tui/screens/markdownlive"
	"crude/tui/screens/shellchat"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/conversation"
)

// Release the drawing between two frames, even on a fast machine.
type delayedDrawings struct {
	reader  *markdownlive.ReadPictures
	release chan struct{}
	rows    int
}

func (d *delayedDrawings) Graphics() ui.ImageGraphics {
	return ui.ImageGraphics{Protocol: tea.ImageKitty, CellWidth: 10, CellHeight: 20}
}

func (d *delayedDrawings) MarkdownPictures() *markdownlive.ReadPictures { return d.reader }

func (d *delayedDrawings) Picture(rendering.MarkdownImage, int) (*ui.Picture, bool) {
	return nil, false
}

func (d *delayedDrawings) draw(ctx context.Context) *ui.Picture {
	select {
	case <-ctx.Done():
		return nil
	case <-d.release:
		return ui.NewPicture(7, d.rows, nil, nil)
	}
}

func (d *delayedDrawings) Math(ctx context.Context, _ string, _ bool, _, _ int) (*ui.Picture, int, error) {
	return d.draw(ctx), 1, nil
}

func (d *delayedDrawings) Mermaid(ctx context.Context, _ string, _, _ int) (*ui.Picture, error) {
	return d.draw(ctx), nil
}

func (d *delayedDrawings) Typst(ctx context.Context, _, _ string, _ bool, _, _ int) (*ui.Picture, int, error) {
	return d.draw(ctx), 1, nil
}

func (d *delayedDrawings) Image(ctx context.Context, _ string, _, _ int) (*ui.Picture, error) {
	return d.draw(ctx), nil
}

type richChat struct {
	t             *testing.T
	view          *shellchat.Screen
	renderer      *chatprojection.Renderer
	host          *ui.Host
	drawing       *delayedDrawings
	msg           conversation.ChatMessage
	version       uint64
	width, height int
}

func newRichChat(t *testing.T, w, h, rows int) *richChat {
	th := theme.DefaultDark()
	v, r := shellchat.New(th), chatprojection.NewRenderer(th)
	d := &delayedDrawings{release: make(chan struct{}), rows: rows}
	d.reader = markdownlive.NewReadPictures(d, "text", false, nil)
	t.Cleanup(d.reader.Close)
	r.SetPictures(d)
	r.SetContentPad(2)
	r.SetSize(w, h)
	r.SetChatAreaBounds(0, h)
	r.BindScroll(v.ScrollModel())
	r.SetStreaming(true)
	host := ui.NewHost(th, v)
	host.Resize(w, h)
	return &richChat{t: t, view: v, renderer: r, host: host, drawing: d, msg: conversation.ChatMessage{InternalID: "answer", Role: conversation.RoleAssistant}, width: w, height: h}
}

func (c *richChat) append(s string) {
	c.msg.Content += s
	c.version++
	if c.version == 1 {
		c.renderer.SyncMessages([]conversation.ChatMessage{c.msg}, 1, 1)
	} else if !c.renderer.SyncChanges([]conversation.ChatMessage{c.msg}, nil, nil, c.version, 1) {
		c.t.Fatal("delta refused")
	}
}

func (c *richChat) frame() (int, string) {
	c.t.Helper()
	s := c.renderer.ExportMessageRowsSnapshot(c.width - 4)
	c.view.SetMessages(s.Rows, shellchat.PaintParams{
		SourceID: s.SourceID, Generation: s.Generation, BaseGeneration: s.BaseGeneration,
		ChangedIndices: s.ChangedIndices, StructureChanged: s.StructureChanged, PaneLineMap: s.PaneLineMap,
		Compose: shellchat.ComposeParams{Theme: theme.DefaultDark(), PadLR: 2, InnerW: c.width - 4, MainSBVisible: true},
	})
	c.host.Layout()
	buf := c.view.PaintTestBuffer(c.width, c.height)
	scroll := c.view.ScrollModel()
	top, size := scroll.ThumbBounds(c.height)
	for y := range c.height {
		glyph := buf.Get(c.width-3, y).Char
		if (glyph == '┃' || glyph == '█') != (y >= top && y < top+size) {
			c.t.Fatalf("row %d: painted %q, thumb %d+%d, height %d", y, glyph, top, size, s.ContentHeight)
		}
	}
	if scroll.Content() != s.ContentHeight || scroll.AutoScroll() && top+size != c.height {
		c.t.Fatalf("scroll metrics disagree: %d / %d, thumb %d+%d", scroll.Content(), s.ContentHeight, top, size)
	}
	return top, strings.TrimSpace(shellchat.PlainRow(buf, 0, c.width-3))
}

func numberedRows(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "- Row%03d\n", i)
	}
	return b.String()
}

func TestRichReplyKeepsReadingPosition(t *testing.T) {
	for _, tc := range []struct {
		name, block string
		rows        int
	}{
		{"equation", "$$\n\\frac{a}{b}\n$$", 14},
		{"diagram", "```mermaid\ngraph TD\nA-->B\n```", 21},
		{"typst", "```typst\n$x$\n```", 13},
		{"photo", "![test](test.png)", 2},
		{"inline", "Text $x$ here.", 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newRichChat(t, 96, 24, tc.rows)
				c.append("Starting here.\n\n" + tc.block + "\n\n" + numberedRows(65))
				c.frame()
				synctest.Wait()
				c.renderer.SetStreaming(false)
				c.frame()
				s := c.view.ScrollModel()
				s.SetAutoScroll(false)
				s.ScrollTo(32)
				top, before := c.frame()
				if !strings.Contains(before, "Row") {
					t.Fatal(before)
				}
				c.host.Handle(tea.MouseWheelMsg{X: 5, Y: 4, Button: tea.MouseWheelUp})
				up, read := c.frame()
				if up > top || read == before {
					t.Fatalf("wheel did not move up: %d/%s -> %d/%s", top, before, up, read)
				}
				old := s.Content()
				close(c.drawing.release)
				synctest.Wait()
				if !c.renderer.PicturesReady() {
					t.Fatal("reply stopped waiting")
				}
				after, now := c.frame()
				if old == s.Content() {
					t.Fatal("the drawing must change the layout")
				}
				if now != read || after != up || s.AutoScroll() {
					t.Errorf("drawing settled: height %d -> %d, top text %q -> %q, thumb %d -> %d", old, s.Content(), read, now, up, after)
				}
				c.host.Handle(tea.MouseWheelMsg{X: 5, Y: 4, Button: tea.MouseWheelUp})
				next, line := c.frame()
				if next > up || line == now {
					t.Errorf("up reversed or stalled: %d -> %d; %q -> %q", up, next, now, line)
				}
				c.host.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
				c.frame()
				if !s.AutoScroll() || s.Offset() != s.MaxOffset() {
					t.Fatal("End did not restore following")
				}
			})
		})
	}
}

func TestDrawingCompletionSurvivesStreamToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newRichChat(t, 80, 16, 12)
		c.append(numberedRows(20) + "\n$$x$$\n\nWriting")
		c.frame()
		synctest.Wait()
		c.append(" more")
		c.frame()
		old := c.view.ScrollModel().Content()
		close(c.drawing.release)
		synctest.Wait()
		if !c.renderer.PicturesReady() {
			t.Error("a token discarded the pending equation")
		}
		c.frame()
		if c.view.ScrollModel().Content() <= old {
			t.Error("equation did not replace the placeholder while streaming")
		}
	})
}

func TestFollowingRichStreamDoesNotBounce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newRichChat(t, 96, 32, 2)
		c.append(numberedRows(34))
		last, _ := c.frame()
		close(c.drawing.release)
		for i := range 5 {
			c.append(fmt.Sprintf("\n```mermaid\ngraph LR\nA-->B%d\nB%d-->C\nC-->D\nD-->E\n```\n", i, i))
			top, _ := c.frame()
			synctest.Wait()
			c.renderer.PicturesReady()
			ready, _ := c.frame()
			if top < last || ready < top {
				t.Errorf("chart %d: thumb top %d -> %d -> %d while following", i, last, top, ready)
			}
			last = ready
		}
		c.renderer.SetStreaming(false)
		c.frame()
		s := c.view.ScrollModel()
		_, size := s.ThumbBounds(c.height)
		if size != max(1, c.height*c.height/s.Content()) {
			t.Errorf("settled thumb still reflects estimates")
		}
	})
}
