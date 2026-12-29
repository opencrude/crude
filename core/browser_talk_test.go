package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/internal/audio"
	"crude/internal/callstream"
	"crude/types/setting"
	"crude/types/voicelink"
	"crude/workspace"
	"github.com/coder/websocket"
)

// A real paired session crosses three carriers. The provider must see one
// call, one continuous utterance and one turn end. Its answer arrives while
// the phone is away. Neither a lost last write nor a late End can replay it.
func TestBrowserTalkSurvivesCarrierLoss(t *testing.T) {
	setCoreTestHome(t, t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	arrivals := make(chan int, 200)
	reply := make(chan struct{})
	done := make(chan struct{}, 2)
	var opened, commits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.CloseNow() }()
		opened.Add(1)
		defer func() { done <- struct{}{} }()
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			var m struct{ Type, Audio string }
			if json.Unmarshal(b, &m) != nil {
				return
			}
			switch m.Type {
			case "session.update":
				if c.Write(ctx, websocket.MessageText, []byte(`{"type":"session.updated"}`)) != nil {
					return
				}
			case "input_audio_buffer.append":
				pcm, e := base64.StdEncoding.DecodeString(m.Audio)
				if e != nil || len(pcm) != 2*audio.FrameSamples {
					t.Errorf("invalid microphone frame: %d bytes", len(pcm))
					return
				}
				arrivals <- int(audio.Samples(pcm)[0]) / 200
			case "input_audio_buffer.commit":
				commits.Add(1)
				arrivals <- 0
				select {
				case <-ctx.Done():
					return
				case <-reply:
				}
				for _, event := range []string{
					`{"type":"conversation.item.input_audio_transcription.completed","item_id":"person","transcript":"How long is the next meeting?"}`,
					`{"type":"response.created"}`,
					`{"type":"response.audio_transcript.delta","item_id":"answer","delta":"Ten minutes."}`,
					`{"type":"response.audio.delta","item_id":"answer","delta":"gDuAO4A7gDs="}`,
					`{"type":"response.audio_transcript.done","item_id":"answer","transcript":"Ten minutes."}`,
					`{"type":"response.done"}`,
				} {
					if c.Write(ctx, websocket.MessageText, []byte(event)) != nil {
						return
					}
				}
			}
		}
	}))
	defer server.Close()
	f := remoteJourneyFixture(t)
	f.r.mu.Lock()
	f.r.factory = voiceFactory(t, server.URL)
	f.r.mu.Unlock()
	admin := remoteClient(t, f.localDial, "talk-host")
	identity, _, err := f.pair(t, admin, "Talk test", true)
	if err != nil {
		t.Fatal(err)
	}
	dial := f.dial(identity)
	carriers := make(chan corewire.Conn, 5)
	client := remoteClient(t, func(ctx context.Context) (corewire.Conn, error) {
		c, err := dial(ctx)
		if err == nil {
			carriers <- c
		}
		return c, err
	}, "talk-phone")
	var attached coreprotocol.AttachResult
	if err := client.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: t.TempDir()}, &attached); err != nil {
		t.Fatal(err)
	}
	start := voicelink.Start{Activity: voicelink.ActivityConverse, Engine: setting.VoiceEngineRealtime, AgentID: "same-agent", PushToTalk: true, Route: setting.VoiceRoute{AccountID: "local", Model: "live-test"}}
	stream, err := client.OpenVoice(ctx, attached.WorkspaceID, start)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	ready := func() {
		t.Helper()
		m, err := stream.Recv()
		if err != nil || m.Ready == nil || m.Ready.Engine != start.Engine {
			t.Fatalf("no ready: %+v %v", m, err)
		}
	}
	ready()
	f.r.mu.Lock()
	session := f.r.clients[client.Owner().ClientID]
	f.r.mu.Unlock()
	current := func() *browserTalk { session.mu.Lock(); defer session.mu.Unlock(); return session.talk }
	original := current()
	if original == nil {
		t.Fatal("no retained call")
	}
	cut := func() {
		t.Helper()
		select {
		case c := <-carriers:
			_ = c.Close()
		case <-ctx.Done():
			t.Fatal("no carrier")
		}
		for {
			if _, err := stream.Recv(); err != nil {
				break
			}
		}
		if !stream.CarrierLost() {
			t.Fatal("not a carrier loss")
		}
	}
	resume := func() {
		t.Helper()
		next, err := stream.Reopen(ctx)
		if err != nil {
			t.Fatal(err)
		}
		stream = next.(*coreclient.VoiceStream)
		ready()
		if original != current() || opened.Load() != 1 {
			t.Fatal("replaced the provider or dialogue")
		}
	}
	speak := func(first, last int) {
		t.Helper()
		for n := first; n <= last; n++ {
			frame := make([]int16, audio.FrameSamples)
			for i := range frame {
				frame[i] = int16(n * 200) // distinguish each frame above the speech floor
			}
			if err := stream.Send(voicelink.Up{Audio: audio.Bytes(frame)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	expect := func(n int) {
		t.Helper()
		select {
		case got := <-arrivals:
			if got != n {
				t.Fatalf("provider received %d, want %d", got, n)
			}
		case <-ctx.Done():
			t.Fatalf("missing frame %d", n)
		}
	}
	speak(1, 35)
	for n := 1; n <= 10; n++ {
		expect(n)
	}
	cut()
	speak(36, 65)
	if err := stream.Send(voicelink.Up{Commit: true}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(185 * time.Millisecond)
	resume()
	for n := 11; n <= 65; n++ {
		expect(n)
	}
	expect(0)
	cut()
	close(reply)
	time.Sleep(350 * time.Millisecond)
	resume()
	var heard, said int
	var pcm []int16
	for said == 0 || len(pcm) == 0 {
		m, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if m.Heard != nil && m.Heard.Final {
			heard++
		}
		if m.Said != nil && m.Said.Final {
			said++
		}
		pcm = append(pcm, audio.Samples(m.Audio)...)
	}
	if !slices.Equal(pcm, []int16{15232, 15232, 15232, 15232}) || said != 1 || heard != 1 || commits.Load() != 1 {
		t.Fatalf("heard %d said %d audio %v commits %d", heard, said, pcm, commits.Load())
	}
	cut()
	_ = stream.Close()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("offline hangup retained the provider")
	}
	if opened.Load() != 1 || commits.Load() != 1 {
		t.Fatal("extra call or request")
	}
}

func TestBrowserTalkReturnDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		talk := &browserTalk{ctx: ctx, cancel: cancel, ready: make(chan struct{}), down: callstream.New[voicelink.Down]()}
		close(talk.ready)
		talk.waitForReturn()
		time.Sleep(callstream.Limit - time.Second)
		if !talk.attach() {
			t.Fatal("early timeout")
		}
		time.Sleep(2 * time.Second)
		if ctx.Err() != nil {
			t.Fatal("stale expiry stopped a returned call")
		}
		talk.waitForReturn()
		time.Sleep(callstream.Limit + time.Millisecond)
		synctest.Wait()
		if ctx.Err() == nil || talk.attach() {
			t.Fatal("expired call returned")
		}
	})
}

func TestBrowserTalkEndsWithIncognito(t *testing.T) {
	setCoreTestHome(t, t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	server := voiceServer(t)
	f := remoteJourneyFixture(t)
	f.r.mu.Lock()
	f.r.factory = voiceFactory(t, server.URL)
	f.r.mu.Unlock()
	admin := remoteClient(t, f.localDial, "talk-owner")
	identity, _, err := f.pair(t, admin, "Private phone", true)
	if err != nil {
		t.Fatal(err)
	}
	dial := f.dial(identity)
	carriers := make(chan corewire.Conn, 3)
	client := remoteClient(t, func(ctx context.Context) (corewire.Conn, error) {
		c, err := dial(ctx)
		if err == nil {
			carriers <- c
		}
		return c, err
	}, "talk-private")
	var attached coreprotocol.AttachResult
	if err := client.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: t.TempDir()}, &attached); err != nil {
		t.Fatal(err)
	}
	var person workspace.NewSessionResult
	if err := client.Call(ctx, attached.WorkspaceID, coreprotocol.NewSession, &coreprotocol.InvocationSessionRequest{Incognito: true}, &person); err != nil || person.OrchID == "" {
		t.Fatal("no private chat", err, person.Error)
	}
	stream, err := client.OpenVoice(ctx, attached.WorkspaceID, voicelink.Start{Activity: voicelink.ActivityConverse, Engine: setting.VoiceEngineRelay, AgentID: person.OrchID})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if m, err := stream.Recv(); err != nil || m.Ready == nil {
		t.Fatal("no private call", err)
	}
	_ = (<-carriers).Close()
	for {
		if _, err := stream.Recv(); err != nil {
			break
		}
	}
	next, err := stream.Reopen(ctx)
	if err != nil {
		t.Fatalf("client did not resume the ordinary attachment: %v", err)
	}
	defer next.Close()
	if m, err := next.Recv(); err == nil || m.Ready != nil {
		t.Fatal("private microphone returned after the creator left")
	}
}
