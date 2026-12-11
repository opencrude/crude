package session

import (
	"context"
	"crypto/sha256"
	"reflect"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/internal/providersim"
	"crude/types/attachment"
	captypes "crude/types/capability"
	recoverytypes "crude/types/recovery"
)

// mentionRuntime resolves every mention to one fixed text.
type mentionRuntime struct {
	sharingRuntime
	text string
}

func (r mentionRuntime) PrepareMention(context.Context, captypes.RuntimeActor, captypes.MentionTarget) (string, error) {
	return r.text, nil
}

// A storage failure while reading an @ mention keeps the sent message, stops
// before the model and captures the mention on Continue after repair.
func TestCapabilityMentionStorageFailureKeepsMessageAndCapturesOnContinue(t *testing.T) {
	capture := newRequestCapture(t, "mention request completed")
	cfg := modelAttributionConfig(capture.BaseURL(providersim.Chat), "mention-storage-repair")
	s, err := NewWithSessionDir("mention-storage-repair", cfg, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	s.SetWorkDir(t.TempDir())
	const mentionText = "<skill_mention>MENTION-CONTEXT review</skill_mention>"
	s.SetCapabilities(mentionRuntime{text: mentionText}, nil)
	target := captypes.MentionTarget{Kind: captypes.KindSkill, ID: "review", Scope: captypes.ScopeApplication, Revision: strings.Repeat("ab", sha256.Size)}
	chip, err := sessiondb.NewCapabilityMention(target, "review")
	if err != nil {
		t.Fatal(err)
	}
	ref := sessiondb.Reference{ID: "mention", SessionID: s.sessionID, Kind: chip.Kind, Label: chip.Label, Title: chip.Title, Content: chip.Content, Inline: chip.Inline}
	if err := sessiondb.InsertPromptReference(s.db, ref); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`ALTER TABLE prompt_references RENAME TO unavailable_references`); err != nil {
		t.Fatal(err)
	}
	sender := newMockEventSender()
	o, err := s.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	input := provider.InputWithRefs(ref.Label+" check the evidence", []string{ref.ID})
	input.AttachmentSpans = []attachment.Target{{ReferenceID: ref.ID, Label: ref.Label, End: len([]rune(ref.Label))}}
	intent, err := s.PrepareInputAdmission(o.ID, input, 1)
	if err != nil {
		t.Fatal(err)
	}
	input.InternalID = intent.InputID
	if result := s.CommitInputAdmission(t.Context(), intent); !result.Accepted() || result.Receipt.InputID != input.InternalID {
		t.Fatalf("a storage failure discarded the sent message: %+v", result)
	}
	var status recoverytypes.Status
	deadline := time.After(5 * time.Second)
waitAttention:
	for {
		select {
		case event := <-sender.ch:
			if event.typ == "done" || event.typ == "tool_call" || event.typ == "tool_result" {
				t.Fatalf("unreadable mention advanced execution: %s", event.typ)
			}
			if event.typ == "recovery" {
				if status = event.data.(recoverytypes.Status); status.State == recoverytypes.NeedsAttention {
					break waitAttention
				}
			}
		case <-deadline:
			t.Fatal("unreadable mention did not surface NeedsAttention")
		}
	}
	if status.Summary != "Crude could not prepare the message" || !strings.Contains(status.Action, "Check workspace storage") || len(capture.Requests()) != 0 {
		t.Fatalf("unreadable mention was not actionable or reached the model: %+v requests=%d", status, len(capture.Requests()))
	}
	checkpoint, found, err := sessiondb.LoadRecoveryCheckpoint(s.db, s.sessionID, o.ID)
	if err != nil || !found || !reflect.DeepEqual(checkpoint.PendingInput, input) {
		t.Fatalf("the sent original was not kept unchanged: found=%v err=%v checkpoint=%+v", found, err, checkpoint.PendingInput)
	}
	if _, err := s.db.Exec(`ALTER TABLE unavailable_references RENAME TO prompt_references`); err != nil {
		t.Fatal(err)
	}
	if err := s.RetryRecoveryFor(o.ID, status.ID, status.Generation); err != nil {
		t.Fatalf("Continue after storage repair was rejected: %v", err)
	}
	deadline = time.After(5 * time.Second)
waitDone:
	for {
		select {
		case event := <-sender.ch:
			if event.typ == "done" {
				break waitDone
			}
			if event.typ == "recovery" {
				if recovery := event.data.(recoverytypes.Status); recovery.State == recoverytypes.NeedsAttention && recovery.UpdatedAt.After(status.UpdatedAt) {
					t.Fatalf("Continue after storage repair needed attention again: %+v", recovery)
				}
			}
		case <-deadline:
			t.Fatal("Continue after storage repair did not finish the message")
		}
	}
	observed := capture.Requests()
	if len(observed) != 1 {
		t.Fatalf("repaired request count = %d", len(observed))
	}
	var text strings.Builder
	for _, part := range flattenParts(simRawRequest(observed[0])) {
		if value, ok := part["text"].(string); ok {
			text.WriteString(value)
			text.WriteByte('\n')
		}
	}
	for _, expected := range []string{"check the evidence", mentionText} {
		if strings.Count(text.String(), expected) != 1 {
			t.Fatalf("the repaired request does not contain %q exactly once:\n%s", expected, text.String())
		}
	}
}
