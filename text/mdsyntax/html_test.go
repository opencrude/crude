package mdsyntax

import (
	"fmt"
	"strings"
)

// renderHTML writes the tree as CommonMark reference HTML. It exists only to
// compare the parser with the specification's examples.
func renderHTML(doc *Node, src string) string {
	r := &htmlWriter{src: src}
	r.blocks(doc.Children, false)
	return r.b.String()
}

type htmlWriter struct {
	b   strings.Builder
	src string
}

func (r *htmlWriter) cr() {
	s := r.b.String()
	if len(s) > 0 && s[len(s)-1] != '\n' {
		r.b.WriteByte('\n')
	}
}

func escapeHTML(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "\x00", "�").Replace(s)
}

func normalizeURI(s string) string {
	const keep = ";/?:@&=+$,-_.!~*'()#"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case isAlnum(c) || strings.IndexByte(keep, c) >= 0:
			if c == '%' {
				b.WriteByte(c)
				continue
			}
			b.WriteByte(c)
		case c == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]):
			b.WriteString(s[i : i+3])
			i += 2
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func (r *htmlWriter) blocks(nodes []*Node, tight bool) {
	for _, n := range nodes {
		r.block(n, tight)
	}
}

func (r *htmlWriter) block(n *Node, tight bool) {
	switch n.Kind {
	case Paragraph:
		if tight {
			r.inlines(n.Children)
			return
		}
		r.cr()
		r.b.WriteString("<p>")
		r.inlines(n.Children)
		r.b.WriteString("</p>")
		r.cr()
	case Heading:
		r.cr()
		fmt.Fprintf(&r.b, "<h%d>", n.Level)
		r.inlines(n.Children)
		fmt.Fprintf(&r.b, "</h%d>", n.Level)
		r.cr()
	case ThematicBreak:
		r.cr()
		r.b.WriteString("<hr />")
		r.cr()
	case CodeBlock:
		r.cr()
		r.b.WriteString("<pre><code")
		if n.Info.End > n.Info.Start {
			info := unescape(r.src[n.Info.Start:n.Info.End])
			if f := strings.Fields(info); len(f) > 0 {
				fmt.Fprintf(&r.b, ` class="language-%s"`, escapeHTML(f[0]))
			}
		}
		r.b.WriteString(">")
		r.b.WriteString(escapeHTML(n.Literal))
		r.b.WriteString("</code></pre>")
		r.cr()
	case HTMLBlock:
		r.cr()
		r.b.WriteString(n.Literal)
		r.cr()
	case MathBlock:
		r.cr()
		r.b.WriteString(`<div class="math">` + escapeHTML(n.Literal) + "</div>")
		r.cr()
	case BlockQuote:
		r.cr()
		r.b.WriteString("<blockquote>")
		r.cr()
		r.blocks(n.Children, false)
		r.cr()
		r.b.WriteString("</blockquote>")
		r.cr()
	case List:
		r.cr()
		tag := "ul"
		if n.Ordered {
			tag = "ol"
			if n.Number != 1 {
				fmt.Fprintf(&r.b, `<ol start="%d">`, n.Number)
			} else {
				r.b.WriteString("<ol>")
			}
		} else {
			r.b.WriteString("<ul>")
		}
		r.cr()
		for _, item := range n.Children {
			r.b.WriteString("<li>")
			switch item.Task {
			case 1:
				r.b.WriteString(`<input disabled="" type="checkbox"> `)
			case 2:
				r.b.WriteString(`<input checked="" disabled="" type="checkbox"> `)
			}
			r.blocks(item.Children, n.Tight)
			r.b.WriteString("</li>")
			r.cr()
		}
		r.b.WriteString("</" + tag + ">")
		r.cr()
	case Table:
		r.cr()
		r.b.WriteString("<table>\n<thead>\n")
		for i, row := range n.Children {
			if i == 1 {
				r.b.WriteString("<tbody>\n")
			}
			r.b.WriteString("<tr>\n")
			cell := "td"
			if i == 0 {
				cell = "th"
			}
			for c, td := range row.Children {
				align := ""
				switch n.Aligns[c] {
				case AlignLeft:
					align = ` align="left"`
				case AlignCenter:
					align = ` align="center"`
				case AlignRight:
					align = ` align="right"`
				}
				fmt.Fprintf(&r.b, "<%s%s>", cell, align)
				r.inlines(td.Children)
				fmt.Fprintf(&r.b, "</%s>\n", cell)
			}
			r.b.WriteString("</tr>\n")
			if i == 0 {
				r.b.WriteString("</thead>\n")
			}
		}
		if len(n.Children) > 1 {
			r.b.WriteString("</tbody>\n")
		}
		r.b.WriteString("</table>")
		r.cr()
	}
}

func (r *htmlWriter) inlines(nodes []*Node) {
	for _, n := range nodes {
		r.inline(n)
	}
}

func (r *htmlWriter) inline(n *Node) {
	switch n.Kind {
	case Text:
		r.b.WriteString(escapeHTML(n.Literal))
	case SoftBreak:
		r.b.WriteString("\n")
	case HardBreak:
		r.b.WriteString("<br />\n")
	case CodeSpan:
		r.b.WriteString("<code>" + escapeHTML(n.Literal) + "</code>")
	case Emphasis:
		r.wrap("em", n)
	case Strong:
		r.wrap("strong", n)
	case Strikethrough:
		r.wrap("del", n)
	case Link:
		fmt.Fprintf(&r.b, `<a href="%s"`, escapeHTML(normalizeURI(n.Link.Destination)))
		if n.Link.TitleText != "" {
			fmt.Fprintf(&r.b, ` title="%s"`, escapeHTML(n.Link.TitleText))
		}
		r.b.WriteString(">")
		r.inlines(n.Children)
		r.b.WriteString("</a>")
	case Image:
		fmt.Fprintf(&r.b, `<img src="%s" alt="%s"`, escapeHTML(normalizeURI(n.Link.Destination)), escapeHTML(plainText(n.Children)))
		if n.Link.TitleText != "" {
			fmt.Fprintf(&r.b, ` title="%s"`, escapeHTML(n.Link.TitleText))
		}
		r.b.WriteString(" />")
	case Autolink:
		fmt.Fprintf(&r.b, `<a href="%s">%s</a>`, escapeHTML(normalizeURI(n.Link.Destination)), escapeHTML(n.Literal))
	case RawHTML:
		r.b.WriteString(n.Literal)
	case InlineMath:
		r.b.WriteString(`<span class="math">` + escapeHTML(n.Literal) + "</span>")
	}
}

func (r *htmlWriter) wrap(tag string, n *Node) {
	r.b.WriteString("<" + tag + ">")
	r.inlines(n.Children)
	r.b.WriteString("</" + tag + ">")
}

func plainText(nodes []*Node) string {
	var b strings.Builder
	for _, n := range nodes {
		switch n.Kind {
		case Text, CodeSpan, Autolink, RawHTML, InlineMath:
			b.WriteString(n.Literal)
		case SoftBreak, HardBreak:
			b.WriteString("\n")
		default:
			b.WriteString(plainText(n.Children))
		}
	}
	return b.String()
}
