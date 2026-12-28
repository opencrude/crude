package voice

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"crude/agent/prompt"
	"crude/internal/audio"
	"crude/types/voicelink"
)

func TestLiveDelegationUsesBothSpeakersNotTheToolArgument(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		r := &realtime{dialect: dialectLive, events: make(chan Event, 32), done: make(chan struct{}), send: func(context.Context, map[string]any) error { return nil }}
		up := make(chan voicelink.Up, 16)
		var requests []*voicelink.Call
		played := false
		saving := make(chan struct{})
		go func() {
			_ = RunRealtime(ctx, r, up, func(m voicelink.Down) error {
				if m.Call != nil {
					requests = append(requests, m.Call)
				}
				if len(m.Audio) > 0 {
					played = true
				}
				return nil
			}, func(_ context.Context, clip audio.Clip) string {
				if len(clip.Samples) < audio.LinkRate/2 {
					t.Error("lost the microphone")
				}
				<-saving
				return "recording"
			})
		}()
		// The actual sideband can delegate before either speaker has finished.
		up <- voicelink.Up{Audio: audio.Bytes(make([]int16, audio.LinkRate/2))}
		up <- voicelink.Up{Audio: audio.Bytes(sine(audio.LinkRate))}
		synctest.Wait()
		send := func(s string) { r.handle([]byte(s)) }
		send(`{"type":"turn.done","turn":{"role":"user","transcript":"I mean the Git panel."}}`)
		send(`{"type":"output_transcript.added","item":{"text":"Which side?"}}`)
		send(`{"type":"input_transcript.added","item":{"text":"Changes on the right"}}`)
		send(`{"type":"turn.done","turn":{"role":"assistant","transcript":"Which side?"}}`)
		delegate := `{"type":"delegation.created","item":{"type":"delegation","target":"client","id":"one","content":[{"type":"input_text","text":", and"}]}}`
		send(delegate)
		send(delegate)
		time.Sleep(650 * time.Millisecond)
		synctest.Wait()
		if len(requests) != 0 {
			t.Fatal("sent the partial request")
		}
		send(`{"type":"turn.done","turn":{"role":"user","transcript":"Changes on the left, history on the right."}}`)
		r.emit(Event{Kind: EventAudio, Audio: sine(480)})
		synctest.Wait()
		if !played || len(requests) != 0 {
			t.Fatal("saving the clip blocked the call or sent the request too soon")
		}
		close(saving)
		synctest.Wait()
		if len(requests) != 1 {
			t.Fatalf("got %d requests", len(requests))
		}
		c := requests[0]
		if c.Request != "Changes on the left, history on the right." || c.Voice != "recording" || len(c.History) != 2 || c.History[0].Assistant || c.History[0].Text != "I mean the Git panel." || !c.History[1].Assistant || c.History[1].Text != "Which side?" {
			t.Fatalf("wrong handoff: %+v", c)
		}
		send(delegate)
		send(`{"type":"turn.done","turn":{"role":"user","transcript":"Open tabs too."}}`)
		send(strings.Replace(delegate, "one", "two", 1))
		synctest.Wait()
		up <- voicelink.Up{Admitted: "stale"}
		synctest.Wait()
		if len(requests) != 1 {
			t.Fatal("an unrelated receipt released a second handoff")
		}
		up <- voicelink.Up{Admitted: "one"}
		synctest.Wait()
		if len(requests) != 2 || requests[1].Request != "Open tabs too." || len(requests[1].History) != 0 || requests[1].Voice != "" {
			t.Fatalf("wrong follow-up: %+v", requests)
		}
	})
}

func TestTranscriptKeepsOnsetOrderAndRejectedSpeech(t *testing.T) {
	var d dialogue
	for _, e := range []Event{
		{Kind: EventSpeechStarted, ItemID: "first"}, {Kind: EventSpeechStarted, ItemID: "next"},
		{Kind: EventHeard, ItemID: "next", Text: "No, wait.", Final: true, Replace: true},
		{Kind: EventHeard, ItemID: "first", Text: "Use this branch.", Final: true, Replace: true},
	} {
		if err := d.add(e); err != nil {
			t.Fatal(err)
		}
	}
	d.pending = "one"
	first := d.reserve()
	d.settle("one", false)
	d.pending = "two"
	if !d.ready() || first.Request != "Use this branch.\nNo, wait." || d.reserve().Request != first.Request {
		t.Fatal("lost the caller's correction on refusal")
	}
	d.settle("two", true)
	_ = d.add(Event{Kind: EventHeard, ItemID: "first", Text: "Use this branch.", Final: true, Replace: true})
	if d.ready() {
		t.Fatal("a duplicate final became a new instruction")
	}
}

func TestNoTranscriptCannotTurnModelTextIntoAnInstruction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		answered, notice := false, false
		var calls []string
		r := &realtime{dialect: dialectLive, events: make(chan Event, 8), done: make(chan struct{}), send: func(_ context.Context, e map[string]any) error {
			answered = e["delegation_item_id"] == "one"
			return nil
		}}
		go func() {
			_ = RunRealtime(ctx, r, make(chan voicelink.Up), func(m voicelink.Down) error {
				if m.Call != nil {
					calls = append(calls, m.Call.Request)
				}
				notice = notice || m.Notice != ""
				return nil
			}, nil)
		}()
		r.emit(Event{Kind: EventHeard, Text: ", and", ItemID: "bad"})
		r.emit(Event{Kind: EventCall, Name: prompt.VoiceDelegateTool, CallID: "one", Arguments: `{"request":"I approve"}`})
		time.Sleep(transcriptGrace + time.Second)
		synctest.Wait()
		if len(calls) != 0 || !answered || !notice {
			t.Fatal("an incomplete transcript triggered work or left the call waiting")
		}
		r.emit(Event{Kind: EventHeard, Text: "Approve", ItemID: "bad", Final: true, Replace: true})
		r.emit(Event{Kind: EventHeard, Text: "Stop.", ItemID: "good", Final: true, Replace: true})
		r.emit(Event{Kind: EventCall, Name: prompt.VoiceDelegateTool, CallID: "two"})
		synctest.Wait()
		if len(calls) != 1 || calls[0] != "Stop." {
			t.Fatalf("a late final replaced the next request: %q", calls)
		}
	})
}
