package session

import (
	"encoding/json"
	"strings"
	"testing"

	"crude/internal/providersim"
)

func TestCompactLiveChildAtItsOwnBoundary(t *testing.T) {
	h := newChildWireHarness(t, CategoryConfig{AccountID: "account", Model: wireChildModel, ModelContextWindow: 200000})
	id := h.launch(map[string]any{"instructions": strings.Repeat("Preserve this detail. ", 1500)})
	first := h.next(h.children, "child first request")
	target, err := h.session.CollaborationStore().Agent(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	prepared, result := h.session.RequestSelfCompaction(t.Context(), target, "child-private-note")
	if prepared.Run != nil || result.OperationID == "" || result.Desc != compactionRequestedText {
		t.Fatalf("child admission: %+v", result)
	}
	if again, repeated := h.session.PrepareControlledCompaction(target); again.Run != nil || repeated.OperationID != result.OperationID || repeated.Desc != compactionPendingText {
		t.Fatalf("duplicate: %+v", repeated)
	}
	if h.session.compactionActive("") {
		t.Fatal("a child acquired the root compaction gate")
	}
	first.reply <- providersim.CallTools(simToolArgs("read", "read_file", map[string]any{"path": "missing.txt"}))
	next := h.next(h.children, "child after checkpoint")
	if raw, _ := json.Marshal(next.body); !strings.Contains(string(raw), "child-private-note") {
		t.Error("the child missed its own note")
	}
	if h.handoffs.Load() != 1 {
		t.Errorf("got %d checkpoint requests", h.handoffs.Load())
	}
	h.finish(next, h.root.ID)
	if op, refusal := h.session.PrepareControlledCompaction(target); op.Run != nil || refusal.Error == "" {
		t.Fatal("a finished child compacted its parent")
	}
}
