package workspace

import (
	"testing"

	"crude/workspace/transcript"
)

func TestConversationStreamImmediateIndependentReaders(t *testing.T) {
	w := newIngressWorkspace(t)
	c := w.AgentMgr.Get("root").State.Messages
	readers := []*transcript.Conversation{transcript.New(), transcript.New(), transcript.New()}
	want := ""
	for i := 0; i < 600; i++ {
		text := []string{"hello ", "world\n", "界🌍", "some more text "}[i%4]
		want += text
		if !w.ApplyAgentEvent(ingressEnvelope("root", "session", "stream_token", uint64(i+1), text)).Accepted {
			t.Fatal("stream rejected")
		}
		if got := c.Messages(); len(got) != 1 || got[0].Content != want {
			t.Fatal("accepted text requires a tick or differs from source events")
		}
		for n, reader := range readers {
			if i%[]int{1, 17, 299}[n] != 0 && i != 599 {
				continue
			}
			d := c.ChangesSince(reader.Version())
			if reader.Version() != 0 && n != 2 && (len(d.Upserts) != 0 || len(d.Appends) != 1 || d.Order != nil) {
				t.Fatal("stream resent a whole message or transcript")
			}
			encoded, err := d.MarshalMsg(nil)
			if err != nil {
				t.Fatal(err)
			}
			var decoded transcript.Delta
			if rest, err := decoded.UnmarshalMsg(encoded); err != nil || len(rest) != 0 {
				t.Fatalf("wire decode: %v", err)
			}
			d = decoded
			if err := reader.InstallDelta(d); err != nil {
				t.Fatal(err)
			}
			if err := reader.InstallDelta(d); err != nil {
				t.Fatal("duplicate changed acceptance:", err)
			}
			if got := reader.Messages(); len(got) != 1 || got[0].Content != want {
				t.Fatalf("reader %d lost/duplicated text", n)
			}
		}
	}
}
