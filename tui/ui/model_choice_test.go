package ui

import (
	"strings"
	"testing"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/types/setting"
)

func TestModelRateKeepsUnitsWithoutTheHeader(t *testing.T) {
	list := NewList("models", NewTokenSet(theme.DefaultDark()))
	list.SetItems([]ListItem{
		ModelOptions([]setting.ModelEntry{{ID: "priced", CacheReadPrice: 0.000125e-6}})[0].ListItem(),
	})
	for _, w := range []int{25, 80} {
		list.ModelRowLayout(w, 1, false)
		list.Layout(LayoutContext{}, Rect{W: w, H: 1})
		buf := surface.NewCellBuffer(w, 1)
		list.Paint(buf, 0, 0, PaintContext{})
		row := formRowText(buf, 0)
		if !strings.Contains(row, "Cache $0.000125 /1M") || !strings.Contains(row, "pri") || strings.Contains(row, "In ") || strings.Contains(row, "Out ") {
			t.Fatalf("width %d: compact cache-only choice = %q", w, row)
		}
	}
}

func TestModelRateDistinguishesZeroFromUnknown(t *testing.T) {
	opts := ModelOptions([]setting.ModelEntry{{ID: "listed", ListedPrices: true}, {ID: "unknown"}})
	if strings.Count(opts[0].Detail, "$0.00 per 1M") != 2 || strings.Contains(opts[0].Detail, "cached read") ||
		strings.Contains(opts[1].Detail, "$") {
		t.Fatalf("zero input/output should not imply free cache reads or an unlisted rate: %+v", opts)
	}
}
