//go:build js

package voice

import (
	"context"
	"errors"
	"net/url"

	"github.com/coder/websocket"
)

// A browser socket cannot carry account headers. A browser build runs no
// voice services: Crude's core holds realtime sessions.
func (c *Client) dial(context.Context, *url.URL) (*websocket.Conn, error) {
	return nil, errors.New("realtime voice runs on Crude's core, not in the browser")
}
