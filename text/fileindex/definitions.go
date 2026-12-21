package fileindex

import (
	"bytes"
	"strings"

	"crude/text/mdsyntax"
)

// Definition carries document context that must survive a moving parse window.
// A Typst rule carries source; a Markdown definition carries its resolved link.
type Definition struct {
	Offset                          int64
	Rule, Label, Destination, Title string
}

// Keep a bounded setup alongside the sparse index. Charge structure as well
// as text, so millions of short definitions cannot fill a response.
const setupLimit = 256 << 10

func (s *Scanner) collect(line []byte, b *Batch) {
	if s.Syntax == Plain {
		return
	}
	if s.Syntax == Typst && len(s.Rule) > 0 {
		if len(s.Rule)+len(line)+1 > setupLimit-s.SetupBytes {
			s.Rule = nil
			return
		}
		s.Rule = append(append(s.Rule, '\n'), line...)
		return
	}
	if s.Fence != 0 || s.Depth != 0 || s.Comment {
		return
	}
	body := bytes.TrimLeft(line, " \t")
	if len(body) == 0 || len(body)+96 > setupLimit-s.SetupBytes {
		return
	}
	switch {
	case s.Syntax == Typst && body[0] == '#':
		if bytes.HasPrefix(body, []byte("#let")) || bytes.HasPrefix(body, []byte("#set")) || bytes.HasPrefix(body, []byte("#show")) || bytes.HasPrefix(body, []byte("#import")) {
			s.RuleStart = s.Off
			s.Rule = bytes.Clone(body)
		}
	case s.Syntax == Markdown && body[0] == '[' && len(line)-len(body) < 4 && bytes.Contains(body, []byte("]:")):
		for label, n := range mdsyntax.ParseBlocks(string(line), 0, mdsyntax.Extended, nil).Refs {
			if n.Link != nil {
				s.add(b, Definition{Offset: s.Off, Label: label, Destination: n.Link.Destination, Title: n.Link.TitleText})
			}
		}
	}
}

func (s *Scanner) finishRule(b *Batch) {
	src := string(s.Rule)
	s.Rule = nil
	for _, n := range mdsyntax.ParseBlocks(src, 0, mdsyntax.TypstMarkup, nil).Blocks {
		if mdsyntax.IsRule(src, n) {
			s.add(b, Definition{Offset: s.RuleStart + int64(n.Start), Rule: strings.Clone(src[n.Start:n.End])})
		}
	}
}

func (s *Scanner) add(b *Batch, d Definition) {
	n := 96 + len(d.Rule) + len(d.Label) + len(d.Destination) + len(d.Title)
	if n <= setupLimit-s.SetupBytes {
		b.Definitions = append(b.Definitions, d)
		s.SetupBytes += n
	}
}
