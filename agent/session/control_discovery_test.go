package session

import (
	"crude/types/control"
	"encoding/json"
	"testing"
)

func TestDiscoveryIsBoundedAndExactForEveryCommand(t *testing.T) {
	all := control.CatalogMatches("")
	offset, total, peak := 0, 0, 0
	for offset < len(all) {
		raw, err := discoveryJSON(all, "", offset)
		if err != nil {
			t.Fatal(err)
		}
		peak = max(peak, len(raw))
		total += len(raw)
		var page []struct {
			ID   string `json:"id"`
			Next *struct {
				Offset int `json:"offset"`
			} `json:"next"`
		}
		if len(raw) > 8192 || json.Unmarshal(raw, &page) != nil || len(page) == 0 {
			t.Fatalf("invalid discovery: %d bytes", len(raw))
		}
		for _, entry := range page {
			d := all[offset]
			if entry.ID != d.ID {
				t.Fatal("discovery skipped a command")
			}
			offset++
			exact, err := discoveryJSON(control.CatalogMatches(d.ID), d.ID, 0)
			var detail []struct {
				ID    string          `json:"id"`
				Input json.RawMessage `json:"input"`
			}
			if err != nil || json.Unmarshal(exact, &detail) != nil || len(detail) != 1 || detail[0].ID != d.ID || string(detail[0].Input) != string(d.Input.Document) {
				t.Errorf("cannot drill into %s", d.ID)
			}
		}
		if next := page[len(page)-1].Next; offset < len(all) && (next == nil || next.Offset != offset) {
			t.Fatal("missing continuation")
		}
	}
	before, _ := json.Marshal(all)
	t.Logf("%d commands: %d bytes unpaged, %d summary bytes, largest page %d", len(all), len(before), total, peak)
}
