//go:build cgo

package terminalvt

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
)

// A terminal can grow while the program still writes a frame for its old
// size: an on-screen keyboard closes, or a window is maximized, during
// output. That frame's scroll must not leave a scroll region of the old
// height behind. The next full redraw would then scroll the top of the
// screen where it means to move down one row.
func TestGrownTerminalKeepsNoOldScrollRegion(t *testing.T) {
	const cols, small, large = 45, 25, 47
	for _, relative := range []bool{false, true} {
		t.Run(fmt.Sprintf("relative=%v", relative), func(t *testing.T) {
			engine := newTestEngine(t, Options{Cols: cols, Rows: small, ScrollbackLines: 10})
			var out bytes.Buffer
			renderer := uv.NewTerminalRenderer(&out, []string{"TERM=xterm-256color", "COLORTERM=truecolor"})
			renderer.SetScrollOptim(true)
			renderer.SetFullscreen(true)
			renderer.SetRelativeCursor(relative)
			renderer.Erase()
			engine.Feed([]byte("\x1b[?1049h"))
			// frame is text from line first between a header and a footer, so
			// that the text scrolls in a region of its own.
			frame := func(rows, first int) string {
				lines := []string{"header", "------"}
				for i := len(lines); i < rows-1; i++ {
					lines = append(lines, fmt.Sprintf("line %03d of the chat", first+i))
				}
				return strings.Join(append(lines, "footer"), "\n")
			}
			draw := func(rows, first int) {
				t.Helper()
				screen := uv.NewScreenBuffer(cols, rows)
				uv.NewStyledString(frame(rows, first)).Draw(screen, screen.Bounds())
				renderer.Render(screen.RenderBuffer)
				if err := renderer.Flush(); err != nil {
					t.Fatal(err)
				}
				engine.Feed(out.Bytes())
				out.Reset()
			}
			draw(small, 0)
			if err := engine.Resize(cols, large); err != nil {
				t.Fatal(err)
			}
			draw(small, 2) // still the old size: the text scrolled by two rows
			renderer.Erase()
			renderer.Resize(cols, large)
			draw(large, 2)
			draw(large, 100) // no row stays: the cursor steps down every row

			p, err := engine.Rows(RowRequest{})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for line := range strings.SplitSeq(text(p), "\n") {
				got = append(got, strings.TrimRight(line, " "))
			}
			if want := frame(large, 100); strings.Join(got[:min(large, len(got))], "\n") != want {
				t.Fatalf("the screen is\n%s\nwant\n%s", strings.Join(got, "\n"), want)
			}
		})
	}
}
