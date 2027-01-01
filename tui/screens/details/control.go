package details

import (
	"hash/maphash"

	"crude/tui/ui"
)

// ControlVirtualList keeps inspection and action dispatch on the same row IDs.
func (c *column) ControlVirtualList() *ui.VirtualList { return c.VirtualList }

var subjectSeed = maphash.MakeSeed()

// ControlEditGeneration fences the list against a different subject even
// when the two tabs have exactly the same controls. No title or value is sent.
func (s *Screen) ControlEditGeneration() uint64 {
	var h maphash.Hash
	h.SetSeed(subjectSeed)
	h.WriteString(s.data.Subject)
	for _, group := range s.data.Groups {
		for _, row := range group.Rows {
			if row.Action {
				// Two symbols at the same ordinal can lead to different destinations.
				h.WriteByte(0)
				h.WriteString(row.Label)
				h.WriteByte(0)
				h.WriteString(row.Value)
			}
		}
	}
	return h.Sum64()
}
