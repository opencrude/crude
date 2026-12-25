package collaboration

import "errors"

type processLock struct{}

// A browser shell never runs the collaboration store: the core owns it.
func acquireProcessLock(string) (*processLock, error) { return nil, errors.ErrUnsupported }

func (*processLock) release() error { return nil }
