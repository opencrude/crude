package shellchat

import "crude/tui/ui"

// transcriptTarget is a projected control inside selectable, virtualized
// text. Selection owns the press/drag/release; this holds only hover state.
type transcriptTarget struct {
	line       int
	action     *ui.Action
	disclosure string
}

func (s *Screen) transcriptTargetAt(ctx ui.EventContext) transcriptTarget {
	line, ok := s.mouseToGlobalLine(ctx.LocalY)
	if !ok {
		return transcriptTarget{}
	}
	row, local, ok := s.transcriptRowAt(line)
	if !ok {
		return transcriptTarget{}
	}
	if col := ctx.LocalX - s.layout.padLR; col >= 0 && local < len(row.Native) {
		for _, span := range row.Native[local].Spans {
			if span.Action != nil {
				logical := s.logicalColumn(line, col, -1)
				if action := inlineActionAt(row.Native[local], logical); action != nil {
					return transcriptTarget{line: line, action: action}
				}
				break
			}
		}
	}
	if id := transcriptDisclosure(row, local); id != "" {
		return transcriptTarget{line: line, disclosure: id}
	}
	return transcriptTarget{}
}

func (s *Screen) setTranscriptHover(target transcriptTarget) ui.Invalidation {
	if s.transcriptHover == target {
		return 0
	}
	s.transcriptHover = target
	return ui.InvalidatePaint
}
