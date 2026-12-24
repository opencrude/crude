package viewmodel

import (
	"crude/tui/placenav"
)

// placesFeature holds Go Back and Go Forward history, and a phone's way back.
type placesFeature struct {
	// history is Go Back / Go Forward (navigation_history.go).
	history   placenav.History
	restoring bool
	// phone is where each page of a phone was opened from (phone_places.go).
	phone phoneTrail
}
