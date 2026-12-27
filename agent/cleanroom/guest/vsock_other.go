//go:build !linux

package guest

import (
	"context"
	"errors"
	"io"
)

// dialHost needs a Linux guest: a clean room always runs Linux.
func dialHost(context.Context, uint32) (io.ReadWriteCloser, error) {
	return nil, errors.New("a clean room guest runs only on Linux")
}
