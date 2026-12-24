package ui

// Reading is where a view of a document stands.
type Reading struct {
	// Top, Row and Left are the scroll position in the units of the view.
	Top, Row, Left int
	// Caret is the place of the caret in the text.
	Caret    [2]int
	Revision uint64
}

// ReadingPlace keeps the place of a person in a document while the window
// changes its size. A small window moves the text to keep the caret in view.
// When the window grows again, the text goes back to where it was, unless the
// person scrolled, moved the caret or edited in the meantime.
type ReadingPlace struct {
	home, given   Reading
	caretShown    bool
	width, height int
	set           bool
}

// Resize starts a change of size. now and caretShown are the state at the old
// size. It returns the place to go to, whether the caret must stay in view
// there, and whether the new size is the one of that place, so that the
// position fits as it is.
func (p *ReadingPlace) Resize(now Reading, caretShown bool, oldW, oldH, newW, newH int) (home Reading, reveal, same bool) {
	if !p.set || now != p.given {
		*p = ReadingPlace{home: now, caretShown: caretShown, width: oldW, height: oldH, set: true}
	}
	return p.home, p.caretShown, p.width == newW && p.height == newH
}

// Holds reports that nobody moved the view since Settle.
func (p *ReadingPlace) Holds(now Reading) bool { return p.set && now == p.given }

// Settle tells where the view stands after its own change of place.
func (p *ReadingPlace) Settle(now Reading) { p.given = now }
