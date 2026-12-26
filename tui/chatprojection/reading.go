package chatprojection

// readingShift follows the first visible Markdown source through reflow. The
// block ordinal distinguishes identical paragraphs. Within a wrapped block the
// copy range identifies the text; a drawing keeps its row within the block.
func readingShift(before, after []PaintLine, top int) int {
	if top <= 0 || top >= len(before) || len(after) == 0 {
		return 0
	}
	for at := top; at < len(before); at++ {
		line := before[at]
		if !line.mappedMarkdown {
			return 0
		}
		for _, span := range line.Spans {
			source := span.Copy
			if !source.Valid() {
				continue
			}
			matches := func(i int) bool {
				for _, part := range after[i].Spans {
					dst := part.Copy
					if dst.Valid() && dst.Text.Block == source.Text.Block && dst.Start <= source.Start && source.Start < dst.End {
						return true
					}
				}
				return false
			}
			// Most changes are below the reader. Search from the previous
			// position so a cursor tick or an append never scans the prefix.
			for distance := 0; at+distance < len(after) || at-distance >= 0; distance++ {
				if i := at + distance; i < len(after) && matches(i) {
					return distance
				}
				if i := at - distance; distance > 0 && i >= 0 && i < len(after) && matches(i) {
					return -distance
				}
			}
			return 0
		}
		if media := line.Media(); media != nil {
			first := at
			for first > 0 && before[first-1].Media() != nil && before[first-1].Media().Block == media.Block {
				first--
			}
			for i := range after {
				if m := after[i].Media(); m != nil && m.Block == media.Block {
					j := i
					for j-i < at-first && j+1 < len(after) && after[j+1].Media() != nil && after[j+1].Media().Block == media.Block {
						j++
					}
					return j - at
				}
			}
			return 0
		}
		// A separator has no text. Keep it with the block below.
	}
	return 0
}
