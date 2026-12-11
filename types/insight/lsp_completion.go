package insight

// CompletionSnippet describes numeric placeholders relative to the expanded
// primary insertion text. It contains no editor state or protocol coordinates.
// Occurrences are in source preorder; Parent is -1 for a root occurrence.
// Stop 0 is the final landing, visited after positive stops in numeric order.
// If absent in the source, a root zero-width Stop 0 is synthesized at text end.
type CompletionSnippet struct {
	// TextSHA256 binds this initial plan to the one expanded primary insertion,
	// never raw snippet syntax or an edited session value. It is not authority.
	TextSHA256  string
	Occurrences []CompletionOccurrence
}

type CompletionOccurrence struct {
	Stop               int
	StartByte, EndByte int
	Parent             int
	Choices            []string
	// Transform marks a derived occurrence; it mirrors Stop but is not editable.
	Transform *SnippetTransform
}

// SnippetTransform is a declarative regex replacement compiled from a local template.
type SnippetTransform struct {
	Pattern string          `json:"pattern"`
	Flags   string          `json:"flags"`
	Format  []SnippetFormat `json:"format"`
}

// SnippetFormat is a literal or a conditional/case-formatted capture reference.
type SnippetFormat struct {
	Text      string  `json:"text,omitempty"`
	Group     *int    `json:"group,omitempty"`
	Operation string  `json:"operation,omitempty"`
	If        *string `json:"if,omitempty"`
	Else      *string `json:"else,omitempty"`
}
