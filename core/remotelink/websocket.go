package remotelink

import (
	"context"
	"errors"

	"github.com/coder/websocket"
)

// WebSocket adapts one binary WebSocket to a Carrier. Text messages are a
// protocol error: a link carries only sealed binary records.
func WebSocket(conn *websocket.Conn) Carrier {
	conn.SetReadLimit(MaxMessage)
	return socketCarrier{conn: conn}
}

type socketCarrier struct{ conn *websocket.Conn }

func (s socketCarrier) ReadMessage(ctx context.Context) ([]byte, error) {
	kind, data, err := s.conn.Read(ctx)
	if err != nil {
		return nil, err
	}
	if kind != websocket.MessageBinary {
		return nil, errors.New("remotelink: text message on a link")
	}
	return data, nil
}

func (s socketCarrier) WriteMessage(ctx context.Context, data []byte) error {
	return s.conn.Write(ctx, websocket.MessageBinary, data)
}

// Close ends the socket at once. The session above already finished its own
// orderly close; a WebSocket closing handshake adds only a delay.
func (s socketCarrier) Close() error { return s.conn.CloseNow() }
