package viewmodel

import (
	tea "charm.land/bubbletea/v2"
)

// imagesFeature holds image placements, the residency of image tabs and the
// pictures that text shows.
type imagesFeature struct {
	motion     pixelMotionState
	residency  imageResidency
	placements []tea.ImagePlacement
	pictures   pictureState
}
