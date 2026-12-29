//go:build !js

package voice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"crude/internal/audio"
	"crude/internal/network"

	"github.com/pion/ice/v4"
	"github.com/pion/logging"
	"github.com/pion/opus"
	"github.com/pion/transport/v5/stdnet"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

// A ChatGPT sign-in reaches realtime voice only over WebRTC: Crude offers a
// call (SDP and the session) to the account's realtime/calls endpoint, sends
// and receives Opus audio on the media track, and exchanges the protocol's
// events on the call's sideband WebSocket, the path the Codex client uses.

// opusRate is the RTP clock and encoder rate of Opus.
const opusRate = 48000

// pathLimit bounds the wait for the media path. A path that works needs one or
// two seconds. After that a new call opens sooner than this one.
const pathLimit = 5 * time.Second

type rtcCall struct {
	*realtime
	checkRoute func() error
	mediaLost  <-chan struct{}
	pc         *webrtc.PeerConnection
	track      *webrtc.TrackLocalStaticSample
	encoder    *opus.Encoder
	up         *audio.Resampler
	mu         sync.Mutex
	pending    []int16 // 48 kHz samples waiting for a whole 20 ms frame
	packet     []byte
	voiced     atomic.Bool
	ready      atomic.Pointer[realtime] // nil until the call is open
}

func (c *Client) dialWebRTC(ctx context.Context, config ConversationConfig) (Conversation, error) {
	// The media track uses ICE, not the HTTP transport used for signaling.
	// Do not leak it onto a direct network when the endpoint requires a proxy.
	endpoint, err := c.endpoint(c.service.Path, false)
	if err != nil {
		return nil, err
	}
	proxy, err := c.mediaProxy(endpoint)
	if err != nil {
		return nil, err
	}
	checkRoute := func() error { return c.directMedia(endpoint) }
	noPath := errNoPath
	engine := &webrtc.MediaEngine{}
	codec := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: opusRate, Channels: 2, SDPFmtpLine: "minptime=10;useinbandfec=1"}
	if err := engine.RegisterCodec(webrtc.RTPCodecParameters{RTPCodecCapability: codec, PayloadType: 111}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	// mDNS candidates only help browsers hide local addresses, and pion's
	// default logger writes to standard error, which a terminal UI owns.
	settings := webrtc.SettingEngine{LoggerFactory: &logging.DefaultLoggerFactory{Writer: io.Discard, DefaultLogLevel: logging.LogLevelDisabled}}
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	// A person waits about ten seconds, not thirty, before the call opens
	// again on the network that works.
	settings.SetICETimeouts(4*time.Second, 6*time.Second, time.Second)
	// A handshake packet that a bad network loses goes out again soon. The
	// default waits one second, then two, then four.
	settings.SetDTLSRetransmissionInterval(400 * time.Millisecond)
	var mux proxyMux
	if proxy != nil {
		mux.configure(&settings)
		noPath = errMediaLost
		checkRoute = func() error {
			if !proxy.Current() {
				return errMediaLost
			}
			return nil
		}
	} else {
		sockets, err := stdnet.NewNet()
		if err != nil {
			return nil, err
		}
		settings.SetNet(&directNet{sockets, checkRoute})
		if c.mediaIP != nil {
			settings.SetIPFilter(c.mediaIP)
			settings.SetIncludeLoopbackCandidate(true)
		}
	}
	pc, err := webrtc.NewAPI(webrtc.WithMediaEngine(engine), webrtc.WithSettingEngine(settings)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, fmt.Errorf("could not start the voice call: %w", err)
	}
	closePeer := func() { _ = mux.Close(); _ = pc.Close() }
	fail := func(err error) (Conversation, error) {
		closePeer()
		return nil, err
	}
	track, err := webrtc.NewTrackLocalStaticSample(codec, "audio", "crude")
	if err != nil {
		return fail(err)
	}
	sender, err := pc.AddTrack(track)
	if err != nil {
		return fail(err)
	}
	encoder, err := opus.NewEncoder(opus.WithSampleRate(opusRate), opus.WithChannels(1), opus.WithBitrate(32000), opus.WithApplication(opus.ApplicationVoIP))
	if err != nil {
		return fail(err)
	}
	call := &rtcCall{checkRoute: checkRoute, pc: pc, track: track, encoder: encoder, up: audio.NewResampler(audio.LinkRate, opusRate), packet: make([]byte, 1500)}
	pc.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		go call.receive(remote)
	})
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		return fail(err)
	}
	// A direct call posts its gathered addresses. A proxy call posts the
	// original, candidate-free offer and gathers only the resulting tunnels.
	gather := func() error {
		done := webrtc.GatheringCompletePromise(pc)
		if err := pc.SetLocalDescription(offer); err != nil {
			return err
		}
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Second):
			return errors.New("could not find a network path for the voice call")
		}
	}
	local := offer.SDP
	if proxy == nil {
		if err := gather(); err != nil {
			return fail(err)
		}
		local = pc.LocalDescription().SDP
	}
	if err := checkRoute(); err != nil {
		return fail(err)
	}
	answer, callID, err := c.createCall(ctx, local, c.realtimeSession(config))
	if err != nil {
		return fail(err)
	}
	if proxy != nil {
		answer, err = mux.prepare(ctx, proxy, answer)
		if err != nil {
			return fail(err)
		}
		if err := gather(); err != nil {
			return fail(err)
		}
	}
	// The media path and the socket open at the same time: on a slow network
	// each of them takes seconds.
	path := make(chan struct{})
	settled := sync.OnceFunc(func() { close(path) })
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		switch state {
		case webrtc.PeerConnectionStateFailed:
			if r := call.ready.Load(); r != nil {
				r.lose(noPath)
			}
			settled()
		case webrtc.PeerConnectionStateConnected, webrtc.PeerConnectionStateClosed:
			settled()
		}
	})
	// Nothing goes to the service directly before it is told where to answer.
	if err := call.checkRoute(); err != nil {
		return fail(err)
	}
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		return fail(fmt.Errorf("the voice service sent a call answer Crude cannot use: %w", err))
	}
	deadline := time.After(pathLimit)
	sideband, err := c.sidebandEndpoint()
	if err != nil {
		return fail(err)
	}
	conn, err := c.dial(ctx, sideband.JoinPath(callID))
	if err != nil {
		return fail(err)
	}
	r := c.newRealtime(conn)
	r.mediaAudio = true
	call.realtime = r
	closeSocket := r.closer
	r.closer = func() error {
		err := closeSocket()
		closePeer()
		return err
	}
	// Pion accepts writes before the media path exists, but sends no
	// packet. Do not start the microphone or announce reconnection yet.
	select {
	case <-path:
	case <-ctx.Done():
	case <-deadline:
	}
	call.ready.Store(r)
	err = ctx.Err()
	if err == nil {
		err = call.checkRoute()
	}
	if err == nil && pc.ConnectionState() != webrtc.PeerConnectionStateConnected {
		err = noPath
	}
	if err == nil && proxy != nil {
		call.mediaLost, err = mux.selectPath(sender)
	}
	if err != nil {
		_ = r.Close()
		return nil, err
	}
	go call.watch()
	go r.read(conn)
	return call, nil
}

func (c *Client) mediaProxy(endpoint *url.URL) (*network.MediaProxy, error) {
	if transport, ok := c.http.Transport.(*network.Transport); ok {
		return transport.MediaProxy(endpoint)
	}
	return nil, nil
}

func (c *Client) directMedia(endpoint *url.URL) error {
	proxy, err := c.mediaProxy(endpoint)
	if proxy != nil {
		return errNoPath
	}
	return err
}

// watch drops the old path even in silence. Durable opens the next one.
func (call *rtcCall) watch() {
	var waiting time.Time
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-call.done:
			return
		case <-call.mediaLost:
			call.lose(errMediaLost)
			return
		case <-ticker.C:
			if err := call.checkRoute(); err != nil {
				_ = call.pc.Close() // first: the reader of the events can be slow
				call.lose(err)
				return
			}
			// A live track sends silence too. A late ping proves nothing,
			// but neither media nor messages returned since the person
			// spoke. Never infer loss from a quiet or not-yet-started call.
			if !waiting.IsZero() && min(call.socket.silent(), call.media.silent()) < time.Since(waiting) {
				waiting = time.Time{}
			}
			if call.voiced.Swap(false) && waiting.IsZero() && call.media.at.Load() != 0 {
				waiting = time.Now()
			}
			if !waiting.IsZero() && time.Since(waiting) >= 2*time.Second {
				call.lose(errNoPath)
				return
			}
		}
	}
}

func (c *Client) sidebandEndpoint() (*url.URL, error) {
	u, err := url.Parse(c.service.Sideband)
	if err != nil {
		return nil, err
	}
	base, err := url.Parse(c.account.BaseURL)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(base.Scheme+"://"+base.Host, c.service.SidebandOrigin) {
		return c.endpoint(u.RequestURI(), true)
	}
	return u, nil
}

// createCall posts the offer and returns the answer SDP and the call ID.
func (c *Client) createCall(ctx context.Context, sdp string, session map[string]any) (string, string, error) {
	u, err := c.endpoint(c.service.Path, false)
	if err != nil {
		return "", "", err
	}
	q := u.Query()
	q.Set("intent", "quicksilver")
	q.Set("architecture", "avas")
	u.RawQuery = q.Encode()
	body, err := json.Marshal(map[string]any{"sdp": sdp, "session": session})
	if err != nil {
		return "", "", err
	}
	resp, err := c.post(ctx, u, "application/json", bytes.NewReader(body), nil)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", "", err
	}
	answer := string(raw)
	if !strings.HasPrefix(strings.TrimSpace(answer), "v=") {
		// Some gateways wrap the answer in JSON.
		var wrapped struct {
			SDP string `json:"sdp"`
		}
		if json.Unmarshal(raw, &wrapped) == nil && wrapped.SDP != "" {
			answer = wrapped.SDP
		}
	}
	location := resp.Header.Get("Location")
	callID := path.Base(strings.TrimRight(location, "/"))
	if location == "" || callID == "." || callID == "/" {
		return "", "", errors.New("the voice service did not name the call")
	}
	return answer, callID, nil
}

// Append encodes the person's audio as 20 ms Opus packets on the track.
func (call *rtcCall) Append(samples []int16) error {
	if err := call.checkRoute(); err != nil {
		return err
	}
	call.mu.Lock()
	defer call.mu.Unlock()
	if audio.Level(samples) > audio.SpeechFloor {
		call.voiced.Store(true)
	}
	call.pending = append(call.pending, call.up.Process(samples)...)
	const frame = opusRate / 50
	for len(call.pending) >= frame {
		n, err := call.encoder.Encode(audio.Bytes(call.pending[:frame]), call.packet)
		if err != nil {
			return fmt.Errorf("could not encode the voice call audio: %w", err)
		}
		call.pending = call.pending[frame:]
		if err := call.track.WriteSample(media.Sample{Data: append([]byte(nil), call.packet[:n]...), Duration: audio.FrameDuration}); err != nil {
			return fmt.Errorf("the voice call stopped: %w", err)
		}
	}
	return nil
}

// turnEnd is the silence that ends a push-to-talk turn: the model hears the
// end of a turn, and a closed microphone sends nothing.
const turnEnd = time.Second

// Commit ends the person's turn.
func (call *rtcCall) Commit() error {
	return call.Append(make([]int16, audio.SamplesIn(turnEnd, audio.LinkRate)))
}

// receive decodes the model's Opus audio from the remote track.
func (call *rtcCall) receive(remote *webrtc.TrackRemote) {
	decoder, err := opus.NewDecoderWithOutput(audio.LinkRate, 1)
	if err != nil {
		return
	}
	pcm := make([]int16, audio.LinkRate*120/1000)
	last := audio.FrameSamples // samples of the packet before
	var order packetOrder
	for {
		packet, _, err := remote.ReadRTP()
		if err != nil {
			return
		}
		if call.ready.Load() == nil {
			continue // nobody listens yet
		}
		call.media.sign()
		for _, p := range order.push(packet.SequenceNumber, packet.Payload) {
			n := last
			switch {
			case p.lost:
				// Fill the gap from the sound before it. A cut would click and
				// take that time from the reply.
				if decoder.DecodePLC(pcm[:n]) != nil {
					clear(pcm[:n])
				}
			case len(p.payload) == 0:
				continue // padding
			default:
				if n, err = decoder.DecodeToInt16(p.payload, pcm); err != nil || n == 0 {
					continue
				}
				last = n
			}
			call.emit(Event{Kind: EventAudio, Audio: append([]int16(nil), pcm[:n]...)})
		}
	}
}

const (
	// heldPackets is how many later packets wait for a missing one, about
	// 60 ms. Without a gap no packet waits.
	heldPackets = 3
	// concealedPackets bounds the sound that fills one gap. After a longer
	// stall the reply goes on at once.
	concealedPackets = 5
	// restartedStream is a jump that no network causes: the sender started again.
	restartedStream = 1000
)

// packetOrder puts the packets of a media track in their order. A network can
// deliver them late, twice, in another order, or not at all.
type packetOrder struct {
	started bool
	next    uint16
	held    map[uint16][]byte
}

// orderedPacket is the next packet to play. lost means that it did not arrive.
type orderedPacket struct {
	payload []byte
	lost    bool
}

// push takes a packet as it arrived and returns those that can play now.
func (o *packetOrder) push(sequence uint16, payload []byte) []orderedPacket {
	ahead := int(int16(sequence - o.next)) // sequence numbers wrap
	if !o.started || ahead > restartedStream || ahead < -restartedStream {
		o.started, o.next, o.held = true, sequence, make(map[uint16][]byte)
		ahead = 0
	}
	if ahead < 0 {
		return nil // it played already, or its gap was filled
	}
	o.held[sequence] = payload
	var out []orderedPacket
	for len(o.held) > 0 {
		if payload, ok := o.held[o.next]; ok {
			delete(o.held, o.next)
			out = append(out, orderedPacket{payload: payload})
			o.next++
			continue
		}
		if len(o.held) <= heldPackets {
			break
		}
		gap := uint16(restartedStream)
		for held := range o.held {
			gap = min(gap, held-o.next)
		}
		for range min(gap, concealedPackets) {
			out = append(out, orderedPacket{lost: true})
		}
		o.next += gap
	}
	return out
}
