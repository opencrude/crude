package viewmodel

import (
	"context"
	"sync/atomic"
	"time"

	"crude/tui/screens/launcher"
)

// launcherFeature is the shell state of the launcher screen and its capability
// reads.
type launcherFeature struct {
	capabilityCancel   context.CancelFunc
	capabilitySequence uint64
	capabilityAt       time.Time
	screen             *launcher.Screen
	loadGen            atomic.Uint64 // generation of the in-flight async launcher load
}
