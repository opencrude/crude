//go:build !js

package kernelruntime

import "github.com/coder/websocket"

func channelOptions(srv *server) *websocket.DialOptions {
	return &websocket.DialOptions{HTTPClient: srv.client, HTTPHeader: srv.headers()}
}
