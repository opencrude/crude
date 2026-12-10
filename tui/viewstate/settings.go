package viewstate

import (
	"strings"
	"unicode"
)

// SettingsPage records placement and navigation only. Form values, filters
// for secret-bearing catalogs and unsaved operation state are never stored.
type SettingsPage struct {
	Scope     string `json:"scope"`
	Category  string `json:"category"`
	Record    string `json:"record,omitempty"`
	Placement string `json:"placement"`
	Pane      int    `json:"pane,omitempty"`
	Working   bool   `json:"working,omitempty"`
	Selected  bool   `json:"selected,omitempty"`
	Last      bool   `json:"last,omitempty"`
}

// MaxSettingsPages bounds the number of placements restored from client data.
const MaxSettingsPages = 32

func validSettingsPages(memory Memory) bool {
	if len(memory.Settings) > MaxSettingsPages {
		return false
	}
	type address struct{ scope, category, record string }
	seen := make(map[address]bool)
	working, last, visibleDeck := false, false, false
	selected := make(map[int]bool)
	for _, page := range memory.Settings {
		if page.Scope != "application" && page.Scope != "workspace" || len(page.Category) == 0 || len(page.Category) > 40 ||
			len(page.Record) > 512 || strings.ContainsFunc(page.Record, unicode.IsControl) {
			return false
		}
		key := address{page.Scope, page.Category, page.Record}
		if seen[key] || working && page.Working || last && page.Last {
			return false
		}
		seen[key], working, last = true, working || page.Working, last || page.Last
		switch page.Placement {
		case "tab":
			if page.Pane < 0 || page.Pane >= len(memory.Panes) || page.Selected && selected[page.Pane] {
				return false
			}
			selected[page.Pane] = selected[page.Pane] || page.Selected
		case "window":
			if page.Working || page.Pane != 0 {
				return false
			}
		case "deck":
			if page.Working || page.Pane != 0 || visibleDeck && page.Selected {
				return false
			}
			visibleDeck = visibleDeck || page.Selected
		default:
			return false
		}
	}
	return true
}
