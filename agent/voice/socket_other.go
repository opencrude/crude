//go:build !js

package voice

import (
	"context"
	"fmt"
	"net/url"
	"time"

	"github.com/coder/websocket"
)

// dial opens a realtime socket with the account's headers.
func (c *Client) dial(ctx context.Context, u *url.URL) (*websocket.Conn, error) {
	headers, err := c.headers(ctx)
	if err != nil {
		return nil, err
	}
	for key, value := range c.service.Headers {
		headers.Set(key, value)
	}
	dialCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(dialCtx, u.String(), &websocket.DialOptions{HTTPClient: c.http, HTTPHeader: headers})
	if err != nil {
		if resp != nil && resp.StatusCode/100 != 2 && resp.StatusCode != 101 {
			defer resp.Body.Close()
			return nil, readStatusError(resp)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("could not open the realtime voice connection: %w", err)
	}
	conn.SetReadLimit(32 << 20)
	return conn, nil
}
