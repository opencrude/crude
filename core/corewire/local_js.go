package corewire

import (
	"context"
	"errors"
	"net"
)

// ErrOwned reports that a live core already owns the data directory's endpoint.
var ErrOwned = errors.New("corewire: another core owns this data directory")

// LocalAddress always fails: a browser reaches the core only over its link.
func LocalAddress(string) (string, error) { return "", errors.ErrUnsupported }

// ReclaimStale always fails in a browser.
func ReclaimStale(context.Context, string) (bool, error) { return false, errors.ErrUnsupported }

// ListenLocal always fails in a browser.
func ListenLocal(context.Context, string) (net.Listener, error) { return nil, errors.ErrUnsupported }

// DialLocal always fails in a browser.
func DialLocal(context.Context, string) (net.Conn, error) { return nil, errors.ErrUnsupported }
