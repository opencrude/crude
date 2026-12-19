package mdsyntax

import (
	"strings"
	"testing"
)

func TestExtensions(t *testing.T) {
	table := func(head string, rows ...string) string {
		return "<table>\n<thead>\n<tr>\n" + head + "</tr>\n</thead>\n" + func() string {
			if len(rows) == 0 {
				return ""
			}
			return "<tbody>\n" + strings.Join(rows, "") + "</tbody>\n"
		}() + "</table>\n"
	}
	tests := []struct{ name, md, html string }{
		{"table", "| foo | bar |\n| --- | --- |\n| baz | bim |\n",
			table("<th>foo</th>\n<th>bar</th>\n", "<tr>\n<td>baz</td>\n<td>bim</td>\n</tr>\n")},
		{"table align", "| abc | defghi |\n:-: | -----------:\nbar | baz\n",
			table("<th align=\"center\">abc</th>\n<th align=\"right\">defghi</th>\n", "<tr>\n<td align=\"center\">bar</td>\n<td align=\"right\">baz</td>\n</tr>\n")},
		{"table pipes", "| f\\|oo  |\n| ------ |\n| b `\\|` az |\n| b **\\|** im |\n",
			table("<th>f|oo</th>\n", "<tr>\n<td>b <code>|</code> az</td>\n</tr>\n", "<tr>\n<td>b <strong>|</strong> im</td>\n</tr>\n")},
		{"table ends at quote", "| abc | def |\n| --- | --- |\n| bar | baz |\n> bar\n",
			table("<th>abc</th>\n<th>def</th>\n", "<tr>\n<td>bar</td>\n<td>baz</td>\n</tr>\n") + "<blockquote>\n<p>bar</p>\n</blockquote>\n"},
		{"table ends at blank", "| abc | def |\n| --- | --- |\n| bar | baz |\nbar\n\nbar\n",
			table("<th>abc</th>\n<th>def</th>\n", "<tr>\n<td>bar</td>\n<td>baz</td>\n</tr>\n", "<tr>\n<td>bar</td>\n<td></td>\n</tr>\n") + "<p>bar</p>\n"},
		{"table cell count", "| abc | def |\n| --- |\n| bar |\n", "<p>| abc | def |\n| --- |\n| bar |</p>\n"},
		{"table ragged", "| abc | def |\n| --- | --- |\n| bar |\n| bar | baz | boo |\n",
			table("<th>abc</th>\n<th>def</th>\n", "<tr>\n<td>bar</td>\n<td></td>\n</tr>\n", "<tr>\n<td>bar</td>\n<td>baz</td>\n</tr>\n")},
		{"table head only", "| abc | def |\n| --- | --- |\n", table("<th>abc</th>\n<th>def</th>\n")},
		{"table after paragraph", "text\n| a |\n| - |\n", "<p>text</p>\n" + table("<th>a</th>\n")},
		{"tasks", "- [ ] foo\n- [x] bar\n", "<ul>\n<li><input disabled=\"\" type=\"checkbox\"> foo</li>\n<li><input checked=\"\" disabled=\"\" type=\"checkbox\"> bar</li>\n</ul>\n"},
		{"strike", "~~Hi~~ Hello, ~there~ world!\n", "<p><del>Hi</del> Hello, <del>there</del> world!</p>\n"},
		{"strike paragraph", "This ~~has a\n\nnew paragraph~~.\n", "<p>This ~~has a</p>\n<p>new paragraph~~.</p>\n"},
		{"strike three", "This will ~~~not~~~ strike.\n", "<p>This will ~~~not~~~ strike.</p>\n"},
		{"www", "www.commonmark.org\n", "<p><a href=\"http://www.commonmark.org\">www.commonmark.org</a></p>\n"},
		{"www path", "Visit www.commonmark.org/help for more information.\n", "<p>Visit <a href=\"http://www.commonmark.org/help\">www.commonmark.org/help</a> for more information.</p>\n"},
		{"www dot", "Visit www.commonmark.org.\n\nVisit www.commonmark.org/a.b.\n", "<p>Visit <a href=\"http://www.commonmark.org\">www.commonmark.org</a>.</p>\n<p>Visit <a href=\"http://www.commonmark.org/a.b\">www.commonmark.org/a.b</a>.</p>\n"},
		{"www parens", "www.google.com/search?q=Markup+(business)\n\nwww.google.com/search?q=Markup+(business)))\n\n(www.google.com/search?q=Markup+(business))\n\n(www.google.com/search?q=Markup+(business)\n",
			"<p><a href=\"http://www.google.com/search?q=Markup+(business)\">www.google.com/search?q=Markup+(business)</a></p>\n<p><a href=\"http://www.google.com/search?q=Markup+(business)\">www.google.com/search?q=Markup+(business)</a>))</p>\n<p>(<a href=\"http://www.google.com/search?q=Markup+(business)\">www.google.com/search?q=Markup+(business)</a>)</p>\n<p>(<a href=\"http://www.google.com/search?q=Markup+(business)\">www.google.com/search?q=Markup+(business)</a></p>\n"},
		{"www entity", "www.google.com/search?q=commonmark&hl=en\n\nwww.google.com/search?q=commonmark&hl;\n", "<p><a href=\"http://www.google.com/search?q=commonmark&amp;hl=en\">www.google.com/search?q=commonmark&amp;hl=en</a></p>\n<p><a href=\"http://www.google.com/search?q=commonmark\">www.google.com/search?q=commonmark</a>&amp;hl;</p>\n"},
		{"www angle", "www.commonmark.org/he<lp\n", "<p><a href=\"http://www.commonmark.org/he\">www.commonmark.org/he</a>&lt;lp</p>\n"},
		{"http", "http://commonmark.org\n\n(Visit https://encrypted.google.com/search?q=Markup+(business))\n", "<p><a href=\"http://commonmark.org\">http://commonmark.org</a></p>\n<p>(Visit <a href=\"https://encrypted.google.com/search?q=Markup+(business)\">https://encrypted.google.com/search?q=Markup+(business)</a>)</p>\n"},
		{"web closing brackets", "See [also https://example.org/a[b]].\n", "<p>See [also <a href=\"https://example.org/a%5Bb%5D\">https://example.org/a[b]</a>].</p>\n"},
		{"email", "foo@bar.baz\n", "<p><a href=\"mailto:foo@bar.baz\">foo@bar.baz</a></p>\n"},
		{"email plus", "hello@mail+xyz.example isn't valid, but hello+xyz@mail.example is.\n", "<p>hello@mail+xyz.example isn't valid, but <a href=\"mailto:hello+xyz@mail.example\">hello+xyz@mail.example</a> is.</p>\n"},
		{"email ends", "a.b-c_d@a.b\n\na.b-c_d@a.b.\n\na.b-c_d@a.b-\n\na.b-c_d@a.b_\n", "<p><a href=\"mailto:a.b-c_d@a.b\">a.b-c_d@a.b</a></p>\n<p><a href=\"mailto:a.b-c_d@a.b\">a.b-c_d@a.b</a>.</p>\n<p>a.b-c_d@a.b-</p>\n<p>a.b-c_d@a.b_</p>\n"},
		{"link text", "[www.a.com](b)\n", "<p><a href=\"b\">www.a.com</a></p>\n"},
		{"math inline", "Area $\\pi r^2$ and $$e=mc^2$$.\n", "<p>Area <span class=\"math\">\\pi r^2</span> and <span class=\"math\">e=mc^2</span>.</p>\n"},
		{"math money", "It costs $5 and $10.\n", "<p>It costs $5 and $10.</p>\n"},
		{"prices before math", "$5 or $10 for $x^2$.\n", "<p>$5 or $10 for <span class=\"math\">x^2</span>.</p>\n"},
		{"tex delimiters", `\(a_i,b_i\) and \[x^2\]` + "\n", "<p><span class=\"math\">a_i,b_i</span> and <span class=\"math\">x^2</span></p>\n"},
		{"math escaped", "\\$x$ and $y\\$z$\n", "<p>$x$ and <span class=\"math\">y\\$z</span></p>\n"},
		{"math block", "$$\na^2\n+b\n$$\nafter\n", "<div class=\"math\">a^2\n+b</div>\n<p>after</p>\n"},
		{"TeX fence protects a standalone equals sign", "\\[\n\\mathrm{ATE}_{RMSE}\n=\n\\sqrt{x}\n\\]\nafter\n", "<div class=\"math\">\\mathrm{ATE}_{RMSE}\n=\n\\sqrt{x}</div>\n<p>after</p>\n"},
		{"math block one line", "$$ x $$\n", "<div class=\"math\"> x </div>\n"},
		{"math block close", "$$a\nb$$\n", "<div class=\"math\">a\nb</div>\n"},
		{"math open", "$$\nx\n", "<div class=\"math\">x</div>\n"},
		{"front matter", "---\ntitle: x\n---\n# Hi\n", "<h1>Hi</h1>\n"},
		{"no front matter", "---\n# Hi\n", "<hr />\n<h1>Hi</h1>\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc := Parse(tt.md, Extended)
			if got := renderHTML(doc, tt.md); got != tt.html {
				t.Errorf("\n--- markdown\n%q\n--- want\n%q\n--- got\n%q", tt.md, tt.html, got)
			}
			checkTree(t, doc, tt.md)
		})
	}
}

// checkTree checks that every span lies in the source and inside its
// parent.
func checkTree(t *testing.T, doc *Node, src string) {
	t.Helper()
	var check func(n *Node)
	check = func(n *Node) {
		spans := []Span{n.Span, n.Content, n.Marker, n.Closer, n.Info, n.TaskBox}
		if n.Link != nil {
			spans = append(spans, n.Link.Dest, n.Link.Title, n.Link.Label)
		}
		for _, s := range spans {
			if s.Start < 0 || s.End > len(src) || s.Start > s.End {
				t.Fatalf("%s has span %v outside the %d-byte source %q", n.Kind, s, len(src), src)
			}
		}
		if n.state != nil || n.ln != (links{}) {
			t.Fatalf("%s keeps parser state", n.Kind)
		}
		for _, c := range n.Children {
			if c.Parent != n {
				t.Fatalf("%s child %s has the wrong parent", n.Kind, c.Kind)
			}
			if c.Start < n.Start || c.End > n.End {
				t.Fatalf("%s %v is outside its parent %s %v in %q", c.Kind, c.Span, n.Kind, n.Span, src)
			}
			check(c)
		}
	}
	check(doc)
}

func TestSpecTrees(t *testing.T) {
	for _, e := range loadSpec(t) {
		checkTree(t, Parse(e.Markdown, Options{}), e.Markdown)
		checkTree(t, Parse(e.Markdown, Extended), e.Markdown)
	}
}

func TestPositions(t *testing.T) {
	src := "# Title #\n\nSome *em* and [link](http://x \"t\").\n\n- [x] done\n"
	doc := Parse(src, Extended)
	at := func(s Span) string { return src[s.Start:s.End] }
	h := doc.Children[0]
	if at(h.Span) != "# Title #" || at(h.Marker) != "#" || at(h.Closer) != "#" || at(h.Content) != "Title" {
		t.Fatalf("heading spans: %q %q %q %q", at(h.Span), at(h.Marker), at(h.Closer), at(h.Content))
	}
	p := doc.Children[1]
	em := p.Children[1]
	if em.Kind != Emphasis || at(em.Span) != "*em*" || at(em.Content) != "em" {
		t.Fatalf("emphasis: %s %q", em.Kind, at(em.Span))
	}
	link := p.Children[3]
	if link.Kind != Link || at(link.Span) != `[link](http://x "t")` || at(link.Content) != "link" ||
		at(link.Link.Dest) != "http://x" || at(link.Link.Title) != "t" || at(link.Closer) != `](http://x "t")` {
		t.Fatalf("link: %q %q %q %q", at(link.Span), at(link.Content), at(link.Link.Dest), at(link.Link.Title))
	}
	item := doc.Children[2].Children[0]
	if at(item.Marker) != "-" || at(item.TaskBox) != "[x]" || item.Task != 2 {
		t.Fatalf("item: %q %q", at(item.Marker), at(item.TaskBox))
	}
	if n := doc.At(strings.Index(src, "em*"), true); n.Kind != Text || n.Parent.Kind != Emphasis {
		t.Fatalf("At found %s", n.Kind)
	}
}

func FuzzParse(f *testing.F) {
	for _, e := range loadSpec(f) {
		f.Add(e.Markdown)
	}
	f.Fuzz(func(t *testing.T, src string) {
		checkTree(t, Parse(src, Extended), src)
	})
}
