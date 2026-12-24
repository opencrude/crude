package rendering

import (
	"slices"
	"strings"

	"mvdan.cc/xurls/v2"

	"crude/tui/cell"
)

// TextLink is a link that plain text names: the byte range [Start, End) of
// the text and its destination.
type TextLink struct {
	Start, End  int
	OriginalEnd int // before an optional file-label projection
	Link        *cell.Link
}

// WebLinks returns the web addresses in text, in order. It finds addresses
// as the editor does and keeps only those that a link may open (http, https
// and mailto).
func WebLinks(text string) []TextLink {
	if !mayHoldWebLink(text) {
		return nil
	}
	var out []TextLink
	for _, at := range xurls.Strict().FindAllStringIndex(text, -1) {
		if link := cell.NewLink(text[at[0]:at[1]], ""); link != nil && !link.File() {
			out = append(out, TextLink{Start: at[0], End: at[1], Link: link})
		}
	}
	return out
}

// Most colons in prose introduce a list or a file coordinate. Only HTTP(S)
// with a host and mailto can survive NewLink. Leave matching and validation
// to xurls and NewLink, including the boundaries around the address.
func mayHoldWebLink(text string) bool {
	for {
		i := strings.IndexByte(text, ':')
		if i < 0 {
			return false
		}
		if strings.HasPrefix(text[i+1:], "//") || i >= 6 && strings.EqualFold(text[i-6:i], "mailto") {
			return true
		}
		text = text[i+1:]
	}
}

// TextLinks returns the links that plain text names, in order: its web
// addresses (WebLinks) and the file references that rendered Markdown links
// in prose (FileReferenceRanges). A file reference inside a web address is
// part of the address. Every surface that shows plain text finds its links
// here, so the same text links the same way wherever it shows.
func TextLinks(text string) []TextLink {
	links := WebLinks(text)
	web := len(links)
	if !mayHoldFileReference(text) {
		return links
	}
	for from, stop := range fileReferenceRanges([]byte(text)) {
		inside := slices.ContainsFunc(links[:web], func(other TextLink) bool { return from < other.End && other.Start < stop })
		if link := cell.NewLink(text[from:stop], ""); link != nil && link.File() && !inside {
			links = append(links, TextLink{Start: from, End: stop, Link: link})
		}
	}
	if web > 0 && len(links) > web {
		slices.SortFunc(links, func(a, b TextLink) int { return a.Start - b.Start })
	}
	return links
}

// mayHoldFileReference is false only when no token of text can hold a path
// separator or an inner dot. A dot at the end of a token is always trimmed,
// so most prose needs no copy and no token scan.
func mayHoldFileReference(text string) bool {
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '/', '\\':
			return true
		case '.':
			if i+1 < len(text) && !strings.ContainsRune(" \t\n\r\v\f<>\"'`,;", rune(text[i+1])) {
				return true
			}
		}
	}
	return false
}
