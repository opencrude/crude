package coreclient

import (
	"context"

	"github.com/coder/websocket"
)

// The browser owns TLS trust and redirects. The link inside the socket still
// authenticates the pinned core.
func dialWebSocket(ctx context.Context, socket, _ string) (*websocket.Conn, error) {
	conn, _, err := websocket.Dial(ctx, socket, nil)
	return conn, err
}
