package viewmodel

import (
	tea "charm.land/bubbletea/v2"
)

// imagesFeature holds inline image placements and their residency.
type imagesFeature struct {
	motion     pixelMotionState
	residency  imageResidency
	placements []tea.ImagePlacement
}
