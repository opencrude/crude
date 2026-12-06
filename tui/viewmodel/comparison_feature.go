package viewmodel

import (
	"context"
	"crude/tui/window"
)

// comparisonFeature is the shell state of side-by-side comparisons: running
// work, searches and the generations that fence reflow.
type comparisonFeature struct {
	work         map[*comparisonWork]struct{}
	searchJobs   map[<-chan struct{}]comparisonSearchSurface
	widthGen     uint64
	geometryGen  uint64
	reflow       bool
	reflowCancel context.CancelFunc
	localDiffs   map[window.TabID]*localDiffView
}
