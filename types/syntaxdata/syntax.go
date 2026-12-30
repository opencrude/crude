// Package syntax defines immutable source-syntax data without loading a parser.
// Wire clients and other neutral contracts must not depend on native runtimes.
package syntaxdata

type LanguageID string

const (
	Go         LanguageID = "go"
	Python     LanguageID = "python"
	JavaScript LanguageID = "javascript"
	TypeScript LanguageID = "typescript"
	TSX        LanguageID = "tsx"
)

// Kind is independent of terminal themes, lexers and semantic providers.
type Kind uint8

const (
	Plain Kind = iota
	Keyword
	Type
	Function
	Builtin
	Property
	Variable
	String
	Number
	Comment
	Operator
	Punctuation
	Constant
	Tag
	Attribute
)

// Span is an exclusive UTF-8 source byte range, never a display or LSP column.
// A complete result partitions the source, including Plain gaps.
type Span struct {
	Start, End uint32
	Kind       Kind
}

// Range is a named syntax node's exclusive UTF-8 source interval.
type Range struct{ Start, End uint32 }

// Bracket is one matched ASCII delimiter and its mate, sorted by Offset.
// Strings/comments never contribute endpoints; unmatched delimiters are absent.
type Bracket struct{ Offset, Mate uint32 }

type Problem struct {
	Start, End uint32
	Missing    bool
}

// Identity fences parser and query changes separately from source revisions.
type Identity struct {
	Language    LanguageID
	Grammar     string
	QueryDigest [32]byte
	Runtime     string
}

// Place is a part of a document with other comment marks than the document: a
// script in a page, or the text between two JSX tags. Places do not overlap
// and follow the source. Style is an index in the styles of the result.
type Place struct {
	Start, End uint32
	Style      uint8
}

// PlaceStyle says how to write a comment in a place: as Language does, or
// between Open and Close when they are set.
type PlaceStyle struct {
	Language    string
	Open, Close string
}

// Result contains no native handles. Its slices belong to the recipient.
// Syntax problems are not compiler diagnostics or project coverage.
type Result struct {
	Revision           uint64
	Identity           Identity
	Spans              []Span
	Selections         []Range
	Brackets           []Bracket
	StructureTruncated bool
	Problems           []Problem
	ProblemsTruncated  bool
	HasError           bool
	Places             []Place
	PlaceStyles        []PlaceStyle
}
