package insight

// LSPHover is one textDocument/hover answer. Text is Markdown when Markdown is
// set and plain text otherwise; an empty Text means the server had nothing to
// say. Range is the source the answer describes, in LSP UTF-16 units, when the
// server reported one.
type LSPHover struct {
	Text     string
	Markdown bool
	Range    *LSPNavigationRange
}
