package kernelruntime

import "github.com/coder/websocket"

// A browser cannot set WebSocket headers. The core opens Jupyter channels.
func channelOptions(*server) *websocket.DialOptions { return nil }
