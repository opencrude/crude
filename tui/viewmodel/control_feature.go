package viewmodel

import (
	"crude/types/inspect"
)

// controlFeature holds the shell's self-control revision and diagnostic reads.
type controlFeature struct {
	revision        uint64
	stamp           [32]byte
	pending         int
	diagnosticReads inspect.Store
}
