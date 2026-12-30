//go:build !cgo

package syntax

import (
	"context"

	"crude/types/syntaxdata"
)

// Session keeps the neutral API in a build without the C parsers.
type Session struct{}

// New reports ErrNoParser for a bundled language, so that the caller can use
// its lexical colors.
func New(id syntaxdata.LanguageID) (*Session, error) {
	if _, err := bundledSource(id); err != nil {
		return nil, err
	}
	return nil, ErrNoParser
}

func (s *Session) Close() {}

// Parse always fails: New never returns a session here.
func (s *Session) Parse(context.Context, uint64, []byte) (syntaxdata.Result, error) {
	return syntaxdata.Result{}, ErrNoParser
}

// SupportsTags is false: tag assistance needs a parser.
func SupportsTags(syntaxdata.LanguageID) bool { return false }

// ClosingTag needs a parser.
func ClosingTag(context.Context, syntaxdata.LanguageID, []byte, int) (string, error) {
	return "", ErrNoParser
}

// CompleteTagSlash needs a parser.
func CompleteTagSlash(context.Context, syntaxdata.LanguageID, []byte, int) (string, error) {
	return "", ErrNoParser
}

// TagNameMate needs a parser.
func TagNameMate(context.Context, syntaxdata.LanguageID, []byte, int, int) (TagRange, TagRange, bool, error) {
	return TagRange{}, TagRange{}, false, ErrNoParser
}

// parse needs a parser. Such a document has the comment marks of its language
// everywhere.
func (s *placeSet) parse(context.Context, syntaxdata.LanguageID, []byte, []struct{}, uint8) error {
	return ErrNoParser
}
