// Package mdsyntax parses Markdown into a tree whose every node keeps its
// exact byte range in the source. It follows CommonMark 0.31 with the GitHub
// extensions (tables, task list items, strikethrough and extended
// autolinks), TeX math between dollar signs and YAML front matter.
//
// A live editor needs more than a renderer does: where each piece of markup
// starts and ends, so that it can hide the markup, show it under the caret
// and map a click back to a byte. Every node keeps its Span; inline markup
// that a renderer drops, such as the two asterisks around strong text, lies
// between a node's Span and its Content.
//
// The package has no terminal, file or editor dependency.
package mdsyntax

// Kind is what a node is.
type Kind uint8

const (
	// Document is the root.
	Document Kind = iota
	// Paragraph holds inline nodes.
	Paragraph
	// Heading holds inline nodes. Level is 1 to 6; Setext marks an
	// underlined heading.
	Heading
	// ThematicBreak is a horizontal rule.
	ThematicBreak
	// CodeBlock is fenced or indented code. Lines are its text lines;
	// Info is the fence's info string.
	CodeBlock
	// HTMLBlock is raw HTML. Lines are its lines.
	HTMLBlock
	// MathBlock is display TeX between $$ lines. Lines are its lines.
	MathBlock
	// FrontMatter is YAML between --- lines at the start. Lines are its lines.
	FrontMatter
	// BlockQuote holds blocks.
	BlockQuote
	// List holds ListItem nodes.
	List
	// ListItem holds blocks. Task is set for a task list item.
	ListItem
	// Table holds TableRow nodes; the first row is the header.
	Table
	// TableRow holds TableCell nodes.
	TableRow
	// TableCell holds inline nodes.
	TableCell
	// LinkDefinition is a link reference definition. Dest and Title are
	// its parts; Label is its label.
	LinkDefinition

	// Text is literal text. Literal is the text with escapes and entities
	// decoded.
	Text
	// SoftBreak is a line ending inside a paragraph.
	SoftBreak
	// HardBreak is a line ending after two spaces or a backslash.
	HardBreak
	// CodeSpan is inline code. Literal is its text.
	CodeSpan
	// Emphasis holds inline nodes.
	Emphasis
	// Strong holds inline nodes.
	Strong
	// Strikethrough holds inline nodes.
	Strikethrough
	// Link holds the inline nodes of its text. Destination and TitleText
	// are decoded; Dest and Title are their source when the link is inline.
	Link
	// Image holds the inline nodes of its description, as Link does.
	Image
	// Autolink is a URL or email address. Destination is its target and
	// Literal its text.
	Autolink
	// RawHTML is an inline HTML tag, comment or declaration.
	RawHTML
	// InlineMath is TeX between single dollar signs. Literal is the TeX.
	// In Typst it is an equation; Level 2 marks a block equation, written
	// with spaces inside its dollar signs.
	InlineMath

	// CodeExpr is a Typst code line or block that starts with #, such as
	// #set text(size: 12pt) or #figure(...). Info is its first word, the
	// keyword or function name; Lines are its lines; Literal its source.
	CodeExpr
	// Embed is Typst code inside a line of text, such as #box[...]. Marker
	// is its #; Content the expression; Literal its source.
	Embed
)

// String names the kind, as in test output.
func (k Kind) String() string {
	names := [...]string{"document", "paragraph", "heading", "thematic_break", "code_block", "html_block",
		"math_block", "front_matter", "block_quote", "list", "item", "table", "table_row", "table_cell",
		"link_definition", "text", "softbreak", "linebreak", "code", "emph", "strong", "strikethrough",
		"link", "image", "autolink", "html_inline", "math_inline", "code_expr", "embed"}
	if int(k) < len(names) {
		return names[k]
	}
	return "unknown"
}

// IsBlock reports a block-level kind.
func (k Kind) IsBlock() bool { return k <= LinkDefinition || k == CodeExpr }

// Span is a byte range [Start, End) in the source.
type Span struct {
	Start, End int
}

// Len is the span's length in bytes.
func (s Span) Len() int { return s.End - s.Start }

// Contains reports whether offset lies in [Start, End].
func (s Span) Contains(offset int) bool { return offset >= s.Start && offset <= s.End }

// Line is one text line of a block, without its container prefix or line
// ending. Pad is the number of spaces that a tab partly used by the prefix
// leaves in front of the text.
type Line struct {
	Span
	Pad int
}

// Align is a table column's alignment.
type Align uint8

// The column alignments that a table's delimiter row can set.
const (
	AlignNone Align = iota
	AlignLeft
	AlignCenter
	AlignRight
)

// Node is one block or inline element.
type Node struct {
	Kind Kind
	// Setext marks a heading underlined with = or -.
	Setext bool
	// Fenced marks a fenced code block; Fence is its character.
	Fenced bool
	Fence  byte
	// Ordered, Number, Delimiter and Tight describe a list and its items.
	Ordered   bool
	Delimiter byte
	Tight     bool
	// Task is 0 for an item that is not a task, 1 for [ ] and 2 for [x].
	// TaskBox is the box's source, brackets included.
	Task uint8
	// parsed marks a block whose inline content has been parsed.
	parsed bool

	// Level is a heading's level, 1 to 6, and 1 for $math$ or 2 for
	// $$math$$ written inside a paragraph.
	Level  int
	Number int

	// Span covers the whole element, markup included, without a final line
	// ending.
	Span
	// Content is the part that a reader sees as text: a heading's text
	// without its # signs, emphasis without its asterisks, a link's text
	// without brackets, a code span without backticks. It is empty for
	// nodes without such a part.
	Content Span
	// Marker is the markup that opens the element: a heading's # signs, a
	// list item's bullet or number, a block quote's first >, a fence.
	Marker Span
	// Closer is the markup that closes it, when there is some: a closing
	// fence, the ) of an inline link, a closing ATX sequence.
	Closer Span
	// Info is a fenced code block's info string.
	Info    Span
	TaskBox Span

	Parent   *Node
	Children []*Node

	// Lines are the text lines of a code, HTML, math or front matter block,
	// and of a paragraph or heading before inline parsing.
	Lines []Line

	// Literal is decoded text: of Text, CodeSpan, Autolink, RawHTML and
	// InlineMath, and of a code block's lines joined. A LinkDefinition's
	// Literal is its normalized label.
	Literal string

	// Aligns are a table's column alignments.
	Aligns []Align

	// Link describes a Link, Image, Autolink or LinkDefinition.
	Link *LinkInfo

	// state and ln are parser bookkeeping, empty after Parse returns.
	state *blockState
	ln    links
}

// LinkInfo is the target of a link, image, autolink or definition.
type LinkInfo struct {
	// Dest and Title are the destination and title in the source, when
	// written there. Label is a reference link's or definition's label.
	Dest, Title, Label Span
	// Destination and Title are decoded.
	Destination, TitleText string
}

// Walk calls visit for n and every node below it in document order. When
// visit returns false, Walk skips that node's children.
func (n *Node) Walk(visit func(*Node) bool) {
	if !visit(n) {
		return
	}
	for _, child := range n.Children {
		child.Walk(visit)
	}
}

// At returns the innermost node whose span contains offset, or nil.
// Inline nodes are searched only when inlines is true.
func (n *Node) At(offset int, inlines bool) *Node {
	if offset < n.Start || offset > n.End {
		return nil
	}
	for _, child := range n.Children {
		if !inlines && !child.Kind.IsBlock() {
			break
		}
		if found := child.At(offset, inlines); found != nil {
			return found
		}
	}
	return n
}

func (n *Node) append(child *Node) {
	child.Parent = n
	n.Children = append(n.Children, child)
}
