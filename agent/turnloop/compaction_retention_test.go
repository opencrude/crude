package turnloop

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
)

func TestAnsweredSourceMetadataIsLocal(t *testing.T) {
	history := provider.NewTextMessage("user", "Already answered: keep the log.")
	history.Origin, history.Visibility = provider.OriginCheckpoint, provider.VisibilityContextOnly
	request := provider.ChatRequest{Model: "model", Messages: []provider.ChatMessage{provider.NewTextMessage("system", "Continue."), history}, MaxOutputTokens: 256}
	for _, protocol := range []provider.Protocol{&provider.OpenAIStandard{}, &provider.OpenAIResponsesStandard{}, &provider.AnthropicStandard{}, &provider.CodexStandard{}, &provider.GeminiStandard{}, &provider.GeminiInteractionsStandard{}, &provider.OllamaStandard{}} {
		t.Run(protocol.Info().ID, func(t *testing.T) {
			request.Messages[1] = history
			before := provider.EstimateMessagesTotal(request.Messages, request.Model)
			want, err := protocol.EncodeRequest(&request)
			if err != nil {
				t.Fatal(err)
			}
			request.Messages[1].AnsweredRequests = []provider.AnsweredRequest{{SourceID: "local-source-id", Text: "keep the log"}}
			got, err := protocol.EncodeRequest(&request)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) || provider.EstimateMessagesTotal(request.Messages, request.Model) != before {
				t.Error("source metadata changed the request or token estimate")
			}
		})
	}
}

func TestRepeatedAnsweredIdentityDoesNotBecomePending(t *testing.T) {
	p := provider.FromPreset("openai-chat", "key", "http://example.invalid")
	a := newTestAgent(t, p, "model")
	a.CompactionRetentionTokens = 1000
	answered := provider.NewTextMessage("user", "Preserve & check.")
	answered.InternalID = "turn-one"
	history := provider.NewTextMessage("user", "Historical block")
	history.Origin, history.Visibility = provider.OriginCheckpoint, provider.VisibilityContextOnly
	history.AnsweredRequests = []provider.AnsweredRequest{{SourceID: answered.InternalID, Text: answered.ContentString()}}
	again := answered
	again.InternalID = "turn-two"
	source := []provider.ChatMessage{provider.NewTextMessage("system", "System"), history, again, answered}
	checkpoint := provider.NewTextMessage("user", "Checkpoint")
	checkpoint.Origin = provider.OriginCheckpoint
	result, err := a.finishCheckpoint(t.Context(), source, nil, checkpoint, "model", 20000, 0, compactOutcome{Role: "root"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Messages) != 4 || len(result.Messages[1].AnsweredRequests) != 1 || result.Messages[1].AnsweredRequests[0].SourceID != answered.InternalID || result.Messages[2].InternalID != again.InternalID {
		t.Fatal("the answered identity was lost or replayed, or a distinct repeated prompt was dropped")
	}
}

// Pictures go to the model once. After a compaction their request names the
// captured files, and only input that the model never had still carries bytes.
func TestCompactionNamesPicturesThatTheModelHad(t *testing.T) {
	copied := filepath.Join(t.TempDir(), "Pasted é IMG1.png")
	if err := os.WriteFile(copied, []byte("picture"), 0o600); err != nil {
		t.Fatal(err)
	}
	picture := provider.ContentPart{Type: "image_url", ImageURL: &provider.ImageURL{URL: "data:image/png;base64,AAAA"}}
	describe := func(path string) provider.ContentPart {
		text := "Reference [Pasted IMG1] (ref-1): image/png attachment."
		if path != "" {
			text += rootprompt.AttachmentSnapshot(path)
		}
		return provider.ContentPart{Type: "text", Text: text}
	}
	request := func(id string, parts ...provider.ContentPart) []provider.ChatMessage {
		input := provider.NewTextMessage("user", "look at "+id)
		input.InternalID = id
		files := provider.NewMultiPartMessage("user", parts)
		files.InternalID, files.Origin, files.Visibility = id+provider.InputReferencesSuffix, provider.OriginRuntimeContext, provider.VisibilityContextOnly
		return []provider.ChatMessage{input, files}
	}
	reply := provider.NewTextMessage("assistant", "")
	reply.ToolCalls = []provider.ToolCall{{ID: "call", Type: "function", Function: provider.FunctionCall{Name: "read_file", Arguments: "{}"}}}
	result := provider.NewTextMessage("tool", "text")
	result.ToolCallID = "call"
	pdf := provider.ContentPart{Type: "document", MimeType: "application/pdf", Filename: "a.pdf", Data: []byte("%PDF")}
	source := slices.Concat([]provider.ChatMessage{provider.NewTextMessage("system", "System")},
		request("seen", describe(copied), picture, describe(copied), pdf),
		request("gone", describe(copied+".missing"), picture, describe(""), picture),
		[]provider.ChatMessage{reply, result}, request("new", describe(copied), picture))
	original := slices.Clone(source)
	checkpoint := provider.NewTextMessage("user", "Checkpoint")
	checkpoint.Origin = provider.OriginCheckpoint

	a := newTestAgent(t, provider.FromPreset("openai-chat", "key", "http://example.invalid"), "model")
	compact := func(source []provider.ChatMessage, tools []provider.ToolDef) map[string]provider.ChatMessage {
		t.Helper()
		outcome, err := a.finishCheckpoint(t.Context(), source, tools, checkpoint, "model", 50_000, 0, compactOutcome{Role: "root"})
		if err != nil {
			t.Fatal(err)
		}
		files := map[string]provider.ChatMessage{}
		for _, message := range outcome.Messages {
			if id := message.ReferenceInputID(); id != "" {
				files[id] = message
			}
		}
		return files
	}
	read := []provider.ToolDef{{Type: "function", Function: provider.FunctionDef{Name: "read_file"}}}
	files := compact(source, read)
	seen := files["seen"]
	if parts := seen.Content.Parts(); len(parts) != 2 || parts[0].Type != "text" || !strings.Contains(parts[0].Text, strconv.Quote(copied)) || !strings.Contains(parts[1].Text, "Not attached again") {
		t.Fatalf("the request sends its files again or does not name them: %+v", parts)
	}
	if seen.InternalID != "seen"+provider.SentReferencesSuffix {
		t.Fatalf("the changed message kept an immutable identity: %s", seen.InternalID)
	}
	if files["gone"].Content != source[4].Content || files["new"].Content != source[8].Content {
		t.Fatal("a file without a copy on disk, or one that the model never had, lost its bytes")
	}
	if !reflect.DeepEqual(source, original) {
		t.Fatal("the source of the archive changed")
	}
	if blind := compact(source, nil); blind["seen"].Content != source[2].Content {
		t.Fatal("an agent that cannot read files lost its picture")
	}
	// The next compaction has nothing more to take out.
	again := compact([]provider.ChatMessage{source[0], source[1], seen, reply, result}, read)
	if !reflect.DeepEqual(again["seen"], seen) {
		t.Fatalf("the second compaction changed the note: %+v", again["seen"])
	}
}
