package imagepreview

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// SourceKind is where an image that a document names comes from.
type SourceKind uint8

const (
	// SourceEmbedded is a data: URI: the image travels in the document.
	SourceEmbedded SourceKind = iota + 1
	// SourceFile is a local file, by path or file: URL.
	SourceFile
	// SourceRemote is a network address. Crude never fetches it to show it.
	SourceRemote
)

// MaxEmbeddedBytes is the largest data: URI payload that is decoded.
const MaxEmbeddedBytes = 2 << 20

// ErrNotEmbedded reports an image source that is not a data: URI.
var ErrNotEmbedded = errors.New("the image is not embedded in the document")

// Classify reports where an image destination points. For a file it also
// returns the path without a file: scheme, query or fragment; a relative path
// stays relative, so the caller resolves it against the document's folder.
func Classify(destination string) (SourceKind, string) {
	destination = strings.TrimSpace(destination)
	switch {
	case destination == "":
		return 0, ""
	case IsDataURI(destination):
		return SourceEmbedded, destination
	case strings.HasPrefix(destination, `\\`):
		return SourceFile, destination // a Windows share path
	case strings.HasPrefix(destination, "//"):
		return SourceRemote, destination // a scheme-relative web address
	}
	// A drive letter parses as a one-letter scheme; it is a path.
	if len(destination) > 2 && destination[1] == ':' && (destination[2] == '/' || destination[2] == '\\') {
		if path, err := url.PathUnescape(destination); err == nil {
			return SourceFile, path
		}
		return SourceFile, destination // a name with a plain % sign
	}
	parsed, err := url.Parse(destination)
	if err != nil {
		return SourceFile, strings.SplitN(destination, "#", 2)[0]
	}
	switch strings.ToLower(parsed.Scheme) {
	case "":
		return SourceFile, parsed.Path // url.Parse unescapes the path once.
	case "file":
		path := parsed.Path
		if parsed.Host != "" && parsed.Host != "localhost" {
			return SourceRemote, destination
		}
		// file:///C:/x has the path /C:/x.
		if len(path) > 3 && path[0] == '/' && path[2] == ':' {
			path = path[1:]
		}
		return SourceFile, path
	default:
		return SourceRemote, destination
	}
}

// IsDataURI reports whether an image source is a data: URI.
func IsDataURI(source string) bool {
	return len(source) > 5 && strings.EqualFold(source[:5], "data:")
}

// DataURI decodes an RFC 2397 data: URI into its payload and media type.
func DataURI(source string) ([]byte, string, error) {
	if !IsDataURI(source) {
		return nil, "", ErrNotEmbedded
	}
	header, payload, ok := strings.Cut(source[5:], ",")
	if !ok {
		return nil, "", errors.New("the data URI has no data")
	}
	params := strings.Split(header, ";")
	mediaType := strings.ToLower(strings.TrimSpace(params[0]))
	encoded := false
	for _, param := range params[1:] {
		if strings.EqualFold(strings.TrimSpace(param), "base64") {
			encoded = true
		}
	}
	if len(payload) > MaxEmbeddedBytes*4/3+4 {
		return nil, "", errors.New("the embedded image is too large")
	}
	var data []byte
	var err error
	if encoded {
		payload = strings.Map(func(r rune) rune {
			if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
				return -1
			}
			return r
		}, payload)
		if unescaped, unescapeErr := url.PathUnescape(payload); unescapeErr == nil {
			payload = unescaped
		}
		data, err = base64.StdEncoding.DecodeString(payload)
		if err != nil {
			data, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(payload, "="))
		}
	} else {
		var text string
		text, err = url.PathUnescape(payload)
		data = []byte(text)
	}
	if err != nil {
		return nil, "", fmt.Errorf("cannot decode the embedded image: %w", err)
	}
	if len(data) > MaxEmbeddedBytes {
		return nil, "", errors.New("the embedded image is too large")
	}
	return data, mediaType, nil
}
