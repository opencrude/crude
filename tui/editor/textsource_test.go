package editor

import "crude/tui/textsource"

// The editor is a text source: the live views edit through it as they edit
// a large file through largetext.
var _ textsource.Text = (*Editor)(nil)
