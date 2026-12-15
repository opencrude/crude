package viewmodel

import "slices"

// paletteRecentLimit is the number of recent commands the palette shows
// above its groups.
const paletteRecentLimit = 5

// paletteFeature owns the command palette of this window.
type paletteFeature struct {
	// model is the open palette; nil while it is closed.
	model *commandPaletteModel
	// recent holds the commands this window ran from the palette, newest
	// first. It is window state and ends with the window.
	recent []string
}

// remember puts a command at the top of the recent commands.
func (p *paletteFeature) remember(id string) {
	p.recent = slices.DeleteFunc(p.recent, func(other string) bool { return other == id })
	p.recent = slices.Insert(p.recent, 0, id)
	if len(p.recent) > paletteRecentLimit {
		p.recent = p.recent[:paletteRecentLimit]
	}
}
