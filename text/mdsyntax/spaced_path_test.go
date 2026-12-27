package mdsyntax

import "testing"

// CommonMark ends a bare destination at the first space, so a link to
// "my image.png" was text. A path that names a file is a destination;
// everything else keeps the meaning CommonMark gives it.
func TestSpacedPathIsADestination(t *testing.T) {
	for _, tt := range []struct{ md, dest, title string }{
		{`![a](my image.png)`, "my image.png", ""},
		{`![a](  my image.png  )`, "my image.png", ""},
		{`![a](my image.png "A title")`, "my image.png", "A title"},
		{`![a](my image.png 'A title')`, "my image.png", "A title"},
		{`![a](my image.png (A title))`, "my image.png", "A title"},
		{`![a](sub dir/Screenshot (1) copy.png)`, "sub dir/Screenshot (1) copy.png", ""},
		{`![a](../my docs/it's 100% done.svg)`, "../my docs/it's 100% done.svg", ""},
		{`![a](C:\Users\me\My Pics\a b.png)`, `C:\Users\me\My Pics\a b.png`, ""},
		{`![a](file:///C:/My Pics/a.png)`, "file:///C:/My Pics/a.png", ""},
		{`![a](تصویر من.png)`, "تصویر من.png", ""},
		{`[a](my notes.md#the end)`, "my notes.md#the end", ""},
		{`[a](my code.go:12:3)`, "my code.go:12:3", ""},
		{"| h |\n|---|\n| ![a](my image.png) |", "my image.png", ""},
		// Standard spellings.
		{`![a](<my image.png>)`, "my image.png", ""},
		{`![a](my%20image.png)`, "my%20image.png", ""},
		{`![a](image.png "my title.png")`, "image.png", "my title.png"},
		// Not a file name: text, as CommonMark reads it.
		{`[a](see the notes)`, "", ""},
		{`[a](https://example.com/my file.png)`, "", ""},
		{`[a](javascript:alert(1) x.png)`, "", ""},
		{`![a](my "image.png)`, "", ""},
		{`![a](my <image.png)`, "", ""},
		{"![a](my\nimage.png)", "", ""},
		{`![a](my image.png`, "", ""},
		{`x[0](a * b.length)`, "", ""},
	} {
		doc := Parse(tt.md, Extended)
		checkTree(t, doc, tt.md)
		var got LinkInfo
		doc.Walk(func(n *Node) bool {
			if n.Kind == Link || n.Kind == Image {
				got = *n.Link
				if source := tt.md[got.Dest.Start:got.Dest.End]; source != tt.dest {
					t.Errorf("%q: the destination's source is %q", tt.md, source)
				}
			}
			return true
		})
		if got.Destination != tt.dest || got.TitleText != tt.title {
			t.Errorf("%q: destination %q, title %q; want %q, %q", tt.md, got.Destination, got.TitleText, tt.dest, tt.title)
		}
	}
}
