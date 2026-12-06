package viewmodel

import (
	"crude/tui/placenav"
)

// placesFeature holds Go Back and Go Forward history.
type placesFeature struct {
	// history is Go Back / Go Forward (navigation_history.go).
	history   placenav.History
	restoring bool
}
