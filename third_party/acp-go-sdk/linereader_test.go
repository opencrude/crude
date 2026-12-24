package acp

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

// A line of any length within the budget arrives whole: the reader has no
// fixed line limit of its own.
func TestLineReaderReadsLinesLongerThanItsBuffer(t *testing.T) {
	big := strings.Repeat("x", 24<<20)
	input := "short\n" + big + "\nlast"
	lines := newLineReader(strings.NewReader(input), 64<<20)
	for _, want := range []string{"short", big, "last"} {
		line, size, err := lines.next()
		if err != nil || string(line) != want || size != len(want) {
			t.Fatalf("line of %d bytes, size %d, err %v; want %d bytes", len(line), size, err, len(want))
		}
	}
	if _, _, err := lines.next(); err == nil {
		t.Fatal("no end after the last line")
	}
}

// A line over the budget is read to its end without being kept, and the
// next line is read as usual.
func TestLineReaderSkipsALineOverTheBudget(t *testing.T) {
	over := `{"jsonrpc":"2.0","id":7,"method":"fs/write_text_file","params":{"content":"` + strings.Repeat("y", 4<<20) + `"}}`
	lines := newLineReader(strings.NewReader(over+"\nnext\n"), 1<<20)
	prefix, size, err := lines.next()
	if err != nil || size != len(over) || len(prefix) != oversizedPrefix {
		t.Fatalf("prefix %d bytes, size %d, err %v", len(prefix), size, err)
	}
	id, method := oversizedMessage(prefix)
	if id == nil || string(*id) != "7" || method != "fs/write_text_file" {
		t.Fatalf("id %v method %q", id, method)
	}
	line, _, err := lines.next()
	if err != nil || !bytes.Equal(line, []byte("next")) {
		t.Fatalf("next line %q, err %v", line, err)
	}
}

// Long notifications that follow each other arrive whole and unchanged: a
// later line never changes an earlier message that waits in the queue.
func TestLongNotificationsArriveWhole(t *testing.T) {
	c2aR, c2aW := io.Pipe()
	a2cR, a2cW := io.Pipe()
	got := make(chan string, 8)
	NewClientSideConnection(&clientFuncs{
		SessionUpdateFunc: func(_ context.Context, n SessionNotification) error {
			content, _ := n.Update.ToolCallUpdate.Content.Value()
			got <- content[0].Content.Content.Text.Text
			return nil
		},
	}, c2aW, a2cR)
	agent := NewAgentSideConnection(agentFuncs{}, a2cW, c2aR)
	var want []string
	for i, size := range []int{66355, 100, 300000, 7} {
		text := strings.Repeat(strings.Repeat("x", 79)+"\n", size/80) + fmt.Sprintf("END%d", i)
		want = append(want, text)
		if err := agent.SessionUpdate(context.Background(), SessionNotification{SessionId: "s", Update: UpdateToolCall("t", WithUpdateContent([]ToolCallContent{ToolContent(TextBlock(text))}))}); err != nil {
			t.Fatal(err)
		}
	}
	for i, text := range want {
		select {
		case update := <-got:
			if !strings.Contains(update, text) {
				t.Fatalf("notification %d: %d bytes arrived, want %d", i, len(update), len(text))
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("notification %d did not arrive", i)
		}
	}
}
