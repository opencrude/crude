package markdownlive

import (
	"bytes"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/text/fileindex"
	"crude/tui/largetext"
	"crude/tui/ui"
)

func TestWindowKeepsDistantRuleAndReference(t *testing.T) {
	for _, tc := range []struct {
		name, head, tail string
		syntax           Syntax
		kind             fileindex.Syntax
	}{
		{"rule", "#let x = 2\n\n", "Sum $x + 1$ here.\n\nend", Typst, largetext.Typst},
		{"reference", "[manual]: handbook.md\n\n", "Open [guide][manual] here.\n\nend", Markdown, largetext.Markdown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.head + strings.Repeat("normal text\n\n", 14000) + tc.tail)
			b, err := fileindex.Scan(t.Context(), bytes.NewReader(src), 0, int64(len(src)), *fileindex.NewScanner(tc.kind))
			if err != nil {
				t.Fatal(err)
			}
			var first string
			for _, direct := range []bool{true, false} {
				doc := largetext.Open(coreprotocol.FileRange{Version: "v", Total: int64(len(src)), Data: src}, false, tc.kind)
				msgs := make(chan tea.Msg, 16)
				v := New(nil, "test", func(msg tea.Msg) { msgs <- msg })
				defer v.Close()
				v.SetSyntax(tc.syntax, "")
				v.BindText(doc)
				v.SetPictures(fakePictures{graphics: true})
				v.Layout(ui.LayoutContext{}, ui.Rect{W: 48, H: 10})
				publish := func() {
					doc.AddIndex("v", largetext.Progress{Definitions: b.Definitions, Points: b.Points, Ends: b.Ends, Done: true})
				}
				if !direct {
					publish()
					for at := int64(48 << 10); at < doc.Len(); at += 48 << 10 {
						v.ScrollDocument(at)
						screen(v)
					}
				}
				doc.Jump(doc.Len())
				screen(v)
				if direct {
					publish()
				}
				settle(t, v, msgs)
				got := strings.Join(screen(v), "\n")
				if !strings.Contains(got, "here.") || strings.Contains(got, "Unknown variable") || strings.Contains(got, "[manual]") {
					t.Fatalf("lost context:\n%s", got)
				}
				if tc.syntax == Typst && !strings.Contains(v.windowRules, "#let x = 2") {
					t.Fatal("no setup")
				}
				if tc.syntax == Markdown {
					ref, ok := v.tree.Refs().Lookup("[manual]")
					if !ok || ref.Link.Destination != "handbook.md" {
						t.Fatal("wrong link")
					}
				}
				if direct {
					first = got
				} else if first != got {
					t.Fatalf("different landing after scroll: %q, %q", first, got)
				}
			}
		})
	}
}
