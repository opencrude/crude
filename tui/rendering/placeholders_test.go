package rendering

import "testing"

func TestImagePlaceholdersAreTheTextsOfTheCells(t *testing.T) {
	for _, id := range []uint32{1, 0x01020304, 0xff00aa11} {
		all := NewImagePlaceholders(id, 240, 200)
		for row := range 200 {
			for col := range 240 {
				if got, want := all.At(row, col), ImagePlaceholder(id, row, col); got != want {
					t.Fatalf("picture %x, cell %d,%d is %q, not %q", id, row, col, got, want)
				}
			}
		}
		if perCell := all.Bytes() / (240 * 200); perCell > 16 {
			t.Fatalf("a cell takes %d bytes", perCell)
		}
	}
}
