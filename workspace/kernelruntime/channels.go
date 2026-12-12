package kernelruntime

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
)

var errChannels = errors.New("the Jupyter connection closed. Check the server and restart the kernel")

// Jupyter's default WebSocket protocol carries all channels on one socket.
// Local ZMTP and server messages meet at the same correlation boundary.
type envelope struct {
	Channel  string          `json:"channel"`
	Header   json.RawMessage `json:"header"`
	Parent   json.RawMessage `json:"parent_header"`
	Metadata json.RawMessage `json:"metadata"`
	Content  json.RawMessage `json:"content"`
}

func (k *kernel) openChannels(ctx context.Context, gen uint64) (*process, error) {
	srv := k.location.server
	ctx, cancel := context.WithTimeout(ctx, k.svc.startTimeout)
	defer cancel()
	if k.remoteID == "" {
		var created struct{ ID string }
		// A cancelled POST can still create a kernel. Allow a bounded response so
		// we learn its ID and can clean it up even if the notebook was closed.
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := srv.call(context.WithoutCancel(ctx), http.MethodPost, "kernels", map[string]string{"name": k.spec.Name}, &created); err != nil {
			return nil, err
		}
		if !specNamePattern.MatchString(strings.ToLower(created.ID)) || strings.Trim(created.ID, ".") == "" || len(created.ID) > 256 {
			return nil, errServerReply
		}
		k.remoteID = created.ID
	} else if err := srv.call(ctx, http.MethodPost, "kernels/"+k.remoteID+"/restart", nil, nil); err != nil {
		return nil, err
	}
	p := newProcess(gen)
	endpoint := srv.base + "kernels/" + k.remoteID + "/channels?session_id=" + p.session
	socket, _, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{HTTPClient: srv.client, HTTPHeader: srv.headers()})
	if err != nil {
		return nil, errors.New("cannot open Jupyter channels. Check WebSocket access")
	}
	socket.SetReadLimit(zmtpMaxMessage)
	p.channels = socket
	p.serverID = k.remoteID
	p.wg.Go(func() {
		defer k.processExited(p)
		defer close(p.exited)
		// Retirement and the heartbeat may already have closed this socket.
		defer func() { _ = socket.CloseNow() }()
		for {
			kind, b, err := socket.Read(context.Background())
			if err != nil {
				return
			}
			channel, m, ok := decodeEnvelope(kind, b)
			if !ok {
				return
			}
			k.receive(p, channel, m)
		}
	})
	p.wg.Go(func() {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-p.exited:
				return
			case <-ticker.C:
				ping, stop := context.WithTimeout(context.Background(), requestTimeout)
				err := socket.Ping(ping)
				stop()
				if err != nil {
					_ = socket.CloseNow()
					return
				}
			}
		}
	})
	return p, nil
}

func decodeEnvelope(kind websocket.MessageType, b []byte) (string, message, bool) {
	// A binary message begins with a big-endian buffer count and offsets.
	// As for ZMTP, the notebook projection needs only the JSON part.
	if kind == websocket.MessageBinary {
		if len(b) < 8 {
			return "", message{}, false
		}
		count := uint64(binary.BigEndian.Uint32(b))
		first := uint64(binary.BigEndian.Uint32(b[4:]))
		if count == 0 || first != 4*(count+1) || first > uint64(len(b)) {
			return "", message{}, false
		}
		end := uint64(len(b))
		if count > 1 {
			end = uint64(binary.BigEndian.Uint32(b[8:]))
		}
		if end < first || end > uint64(len(b)) {
			return "", message{}, false
		}
		b = b[first:end]
	}
	var e envelope
	if json.Unmarshal(b, &e) != nil {
		return "", message{}, false
	}
	m := message{RawHeader: e.Header, RawParent: e.Parent, Metadata: e.Metadata, Content: e.Content}
	if json.Unmarshal(e.Header, &m.Header) != nil || m.Header.MsgType == "" || json.Unmarshal(e.Parent, &m.Parent) != nil {
		return "", message{}, false
	}
	return e.Channel, m, true
}

func (p *process) sendEnvelope(ctx context.Context, channel string, m message) error {
	e := envelope{Channel: channel, Parent: m.RawParent, Metadata: m.Metadata, Content: m.Content}
	e.Header, _ = json.Marshal(m.Header)
	if len(e.Parent) == 0 {
		e.Parent = json.RawMessage("{}")
	}
	if len(e.Metadata) == 0 {
		e.Metadata = json.RawMessage("{}")
	}
	data, err := json.Marshal(e)
	if err != nil || p.channels.Write(ctx, websocket.MessageText, data) != nil {
		return errChannels
	}
	return nil
}
