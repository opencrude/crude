package rendering

import (
	"strings"
	"testing"

	"crude/tui/cell"
	"crude/tui/surface"
)

func TestRenderToSurfaceClearsReusedFrame(t *testing.T) {
	surf := surface.NewSurface("ansi-frame", 12, 2, cell.TransparentBlank())
	RenderToSurface(surf, "stale content\nsecond row")
	if surf.Buffer().Get(0, 0).Char != 's' {
		t.Fatal("initial frame was not rendered")
	}

	RenderToSurface(surf, "new")
	if got := surf.Buffer().Get(0, 0).Char; got != 'n' {
		t.Fatalf("new frame starts with %q, want n", got)
	}
	if got := surf.Buffer().Get(4, 0); !got.Transparent {
		t.Fatalf("old trailing cell survived frame replacement: %#v", got)
	}
	if got := surf.Buffer().Get(0, 1); !got.Transparent {
		t.Fatalf("old second row survived frame replacement: %#v", got)
	}
}

func TestTruncateMiddleVisualPreservesIdentityAndSuffix(t *testing.T) {
	input := "Wrote /home/example/.crude/workspaces/hash/sessions/id/reports/smoke-blocking-errand-report.md +21 <0.1s"
	got := TruncateMiddleVisual(input, 48, "…")
	if VisibleWidth(got) > 48 {
		t.Fatalf("width=%d text=%q", VisibleWidth(got), got)
	}
	if !strings.HasPrefix(got, "Wrote ") || !strings.Contains(got, "…") || !strings.HasSuffix(got, "+21 <0.1s") {
		t.Fatalf("middle elision lost useful context: %q", got)
	}
}

func TestMiddleElisionKeepsWholeGraphemes(t *testing.T) {
	const prefix, suffix = "e\u0301界", "👩‍💻x"
	input := prefix + strings.Repeat("middle", 200) + suffix
	width := VisibleWidth(prefix + "…" + suffix)
	if got := TruncateMiddleVisual(input, width, "…"); got != prefix+"…"+suffix {
		t.Fatalf("split cluster: %q", got)
	}
	for w := range 24 {
		if got := TruncateMiddleVisual(input, w, "…"); VisibleWidth(got) > w {
			t.Fatalf("width %d overflowed with %q", w, got)
		}
	}
}
