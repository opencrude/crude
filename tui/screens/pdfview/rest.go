package pdfview

// rest.go lets a view that nobody sees give its pictures back. Its document,
// place, zoom and selection stay, and the pictures come again from the
// workspace library or the engine.

// PictureBytes is what the view's pictures keep in memory.
func (s *Screen) PictureBytes() int { return s.tileBytes + s.softBytes }

// Hide stops the work for a view that is not on the screen. Its pictures stay
// until Rest.
func (s *Screen) Hide() {
	if s.renderer != nil {
		s.renderer.want(nil)
	}
}

// Rest drops the pictures.
func (s *Screen) Rest() {
	s.Hide()
	clear(s.tiles)
	s.dropSoft()
	clear(s.tileUse)
	clear(s.uploaded)
	s.tileBytes, s.presented, s.fingers = 0, pageFrame{}, fingers{}
}

// Closed reports a view whose tab is gone.
func (s *Screen) Closed() bool { return s.closed }

// Show asks for the pictures that the view lacks.
func (s *Screen) Show() { s.request() }
