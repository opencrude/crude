//go:build !windows

package cleanroomtest

import (
	"context"
	"io"
	"net"
)

func dial(ctx context.Context, socket string) (io.ReadWriteCloser, error) {
	var dialer net.Dialer
	return dialer.DialContext(ctx, "unix", socket)
}
