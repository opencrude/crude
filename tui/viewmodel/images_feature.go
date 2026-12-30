package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

// imagesFeature holds image placements, the residency of image tabs and the
// pictures that text shows.
type imagesFeature struct {
	motion     pixelMotionState
	residency  imageResidency
	placements []tea.ImagePlacement
	frame      []tea.ImagePlacement // corners of the panels (paintFrame)
	boxes      []ui.RoundBox        // scratch of roundBoxes
	// windowCorners keeps the corners of each window, in the order of
	// roundWindows, for the frames that do not paint the window again.
	windowCorners map[string][4]cornerImage
	pictures      pictureState
}
