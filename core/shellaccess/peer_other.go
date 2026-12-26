//go:build !windows && !linux && !darwin

package shellaccess

import "errors"

// A UID or socket pathname does not identify the process that requested access.
func socketPeerPID(int) (int, error) { return 0, errors.ErrUnsupported }
