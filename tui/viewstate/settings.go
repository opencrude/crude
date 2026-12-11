package viewstate

import (
	"strings"
	"unicode"
)

// SettingsPage records one Settings tab's page, the record it shows and where
// it is. Form values, filters for secret-bearing catalogs and unsaved editor
// work are never stored. A page has one tab, so Category is unique.
type SettingsPage struct {
	Category  string `json:"category"`
	Record    string `json:"record,omitempty"`
	Placement string `json:"placement"`
	Pane      int    `json:"pane,omitempty"`
	Selected  bool   `json:"selected,omitempty"`
	Last      bool   `json:"last,omitempty"`
}

// MaxSettingsPages bounds the number of placements restored from client data.
const MaxSettingsPages = 32

func validSettingsPages(memory Memory) bool {
	if len(memory.Settings) > MaxSettingsPages {
		return false
	}
	if memory.SettingsScope != "" && memory.SettingsScope != "application" && memory.SettingsScope != "workspace" {
		return false
	}
	seen := make(map[string]bool)
	last, visibleDeck := false, false
	selected := make(map[int]bool)
	for _, page := range memory.Settings {
		if len(page.Category) == 0 || len(page.Category) > 40 ||
			len(page.Record) > 512 || strings.ContainsFunc(page.Record, unicode.IsControl) {
			return false
		}
		if seen[page.Category] || last && page.Last {
			return false
		}
		seen[page.Category], last = true, last || page.Last
		switch page.Placement {
		case "tab":
			if page.Pane < 0 || page.Pane >= len(memory.Panes) || page.Selected && selected[page.Pane] {
				return false
			}
			selected[page.Pane] = selected[page.Pane] || page.Selected
		case "window":
			if page.Pane != 0 {
				return false
			}
		case "deck":
			if page.Pane != 0 || visibleDeck && page.Selected {
				return false
			}
			visibleDeck = visibleDeck || page.Selected
		default:
			return false
		}
	}
	return true
}
