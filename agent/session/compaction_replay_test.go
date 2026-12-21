package session

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/agent/turnloop"
	"crude/internal/providersim"
)

// The main model and Errand use the same wire, but only the main model
// accepts all four inputs. A text-only writer need not explain which part
// it rejected, and should never receive the unsupported bytes in the first place.
func TestCompactionUsesWriterInputsBeforeSendingHistory(t *testing.T) {
	for _, tt := range []struct {
		name   string
		inputs []string
	}{
		{"text only", []string{}},
		{"image and PDF", []string{"image", "pdf"}},
		{"all", []string{"image", "pdf", "video", "audio"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			parts := []provider.ContentPart{
				{Type: "text", Text: "earlier observation"},
				{Type: "image_url", ImageURL: &provider.ImageURL{URL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(mediaPNG.content)}},
				{Type: "document", MimeType: "application/pdf", Filename: "file.pdf", Data: mediaPDF.content},
				{Type: "video", MimeType: "video/mp4", Filename: "clip.mp4", Data: mediaMP4.content},
				{Type: "audio", MimeType: "audio/wav", Filename: "voice.wav", Data: mediaWAV.content},
				{Type: "text", Text: "later observation"},
			}
			input := provider.NewTextMessage("user", "inspect the files")
			input.InternalID = "active"
			files := provider.NewMultiPartMessage("user", parts)
			files.InternalID, files.Origin, files.Visibility = "active-references", provider.OriginRuntimeContext, provider.VisibilityContextOnly
			older := provider.NewTextMessage("assistant", strings.Repeat("previous work ", 3000))
			older.InternalID = "older"
			history := []provider.ChatMessage{older, input, files}
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				raw, err := io.ReadAll(r.Body)
				if err != nil || !bytes.Contains(raw, []byte("adaptive-errand-model")) ||
					!bytes.Contains(raw, []byte("earlier observation")) || !bytes.Contains(raw, []byte("later observation")) {
					t.Error("wrong writer or missing text around the media")
				}
				for kind, data := range map[string][]byte{"image": mediaPNG.content, "pdf": mediaPDF.content, "video": mediaMP4.content, "audio": mediaWAV.content} {
					present := bytes.Contains(raw, []byte(base64.StdEncoding.EncodeToString(data)))
					if present != slices.Contains(tt.inputs, kind) {
						t.Errorf("writer received %s=%t", kind, present)
					}
					if !present && !strings.Contains(strings.ToLower(string(raw)), "native "+kind+" input is unavailable") {
						t.Errorf("missing explanation for %s", kind)
					}
				}
				if len(tt.inputs) == 0 && bytes.Contains(raw, []byte(`"content":[`)) {
					t.Error("text-only writer received multipart content")
				}
				w.Header().Set("Content-Type", "text/event-stream")
				const checkpoint = "<<<intent>>>\nInspect files.\n<<<work>>>\nEarlier work.\n<<<state>>>\nNo changes.\n<<<continuation>>>\nFinish inspection."
				fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", checkpoint)
			}))
			defer server.Close()
			s, _ := newAdaptiveCompactionSession(t, server.URL, 128000, history)
			profile := s.cfg.Agents.Profiles[s.cfg.Agents.ActiveProfile]
			main, writer := profile.Categories[CategoryDefault], profile.Categories[CategoryErrand]
			main.ModelModalities = []string{"image", "pdf", "audio", "video"}
			writer.ModelModalities = tt.inputs
			profile.Categories[CategoryDefault], profile.Categories[CategoryErrand] = main, writer
			if result := s.HandleCompact(); result.Error != "" || result.Cancelled || calls.Load() != 1 {
				t.Fatalf("compaction took %d requests: %+v", calls.Load(), result)
			}
			for _, messages := range [][]provider.ChatMessage{s.msgs, s.activeContext} {
				if !slices.ContainsFunc(messages, func(m provider.ChatMessage) bool {
					return m.InternalID == files.InternalID && m.Content == files.Content
				}) {
					t.Fatal("writer projection replaced the original attachment")
				}
			}
		})
	}
}

func TestAutomaticCompactionArchivesReplayAndResumesWithoutColdTail(t *testing.T) {
	var extractions, continuations atomic.Int32
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		if request.Model == "adaptive-errand-model" {
			extractions.Add(1)
			return providersim.Text("<<<intent>>>\nPreserve requirements.\n<<<work>>>\nOlder evidence reviewed.\n<<<state>>>\nNo files changed.\n<<<continuation>>>\nContinue the pending request.").WithoutUsage()
		}
		continuations.Add(1)
		text := simText(request.System)
		for _, msg := range request.Messages {
			text += simText(msg.Parts)
		}
		if !strings.Contains(text, "context_checkpoint") || !strings.Contains(text, "pending-requirement") {
			t.Error("continuation omitted the checkpoint or retained pending request")
		}
		if strings.Count(text, "captured pending notes") != 1 || strings.Contains(text, "answered notes") {
			t.Error("continuation lost the pending attachment or replayed an answered attachment")
		}
		if strings.Contains(text, "recent evidence") || strings.Contains(text, "older evidence") {
			t.Error("raw historical evidence reached the cold continuation")
		}
		return providersim.Text("continued after checkpoint").WithoutUsage()
	})
	var history []provider.ChatMessage
	for turn := range 5 {
		history = append(history,
			provider.NewTextMessage("user", fmt.Sprintf("requirement %d", turn)),
			provider.NewTextMessage("assistant", strings.Repeat("older evidence ", 6000)),
		)
	}
	live := provider.NewTextMessage("assistant", "recent evidence")
	live.ProviderItems = []provider.Item{{
		Standard: "openai-responses", Type: "reasoning",
		Data: json.RawMessage(`{ "type": "reasoning", "encrypted_content": "opaque<&>signature", "summary": [] }`),
	}}
	notes := func(text string) provider.ChatMessage {
		m := provider.NewMultiPartMessage("user", []provider.ContentPart{{Type: "text", Text: text}})
		m.Origin, m.Visibility = provider.OriginRuntimeContext, provider.VisibilityContextOnly
		return m
	}
	history = append(history, provider.NewTextMessage("user", "recent requirement"), notes("answered notes"), live,
		provider.NewTextMessage("user", "pending-requirement"), notes("captured pending notes"))
	for i := range history {
		history[i].InternalID = fmt.Sprintf("source-%d", i)
		if history[i].Origin == provider.OriginRuntimeContext {
			history[i].InternalID = history[i-1].InternalID + "-references"
		}
		history[i] = canonicalContextMessage(history[i])
	}
	s, dbPath := newAdaptiveCompactionSession(t, server.BaseURL(providersim.Chat), 200_000, history)
	var deltas []sessiondb.ContextMessageDelta
	for i, message := range history {
		deltas = append(deltas, sessiondb.ContextMessageDelta{Message: message, CreatedAt: int64(i + 1), Turn: i/2 + 1, AgentID: s.sessionID})
	}
	state, err := sessiondb.PublishContext(s.db, sessiondb.ContextPublication{
		SessionID: s.sessionID, AgentID: s.sessionID, ExpectedRevision: 1, TranscriptAppend: deltas,
	})
	if err != nil {
		t.Fatal(err)
	}
	s.contextRevision = state.Revision
	before, err := sessiondb.LoadMessagesWithMeta(s.db)
	if err != nil {
		t.Fatal(err)
	}
	p := provider.FromPreset("openai-chat", "key", server.BaseURL(providersim.Chat))
	p.Model = "replay-tail-main"
	provider.SetModelContext(p.Model, 200_000)
	a := turnloop.NewAgent(p, p.Model, s.logger)
	a.MaxOutputTokens, a.ContextCompactionPercent = 2048, 20
	a.CompactionProvider, err = s.cfg.providerForCategory(s.cfg.CategoryConfig(CategoryErrand))
	if err != nil {
		t.Fatal(err)
	}
	a.CompactionMaxOutput = 2048
	var revision uint64
	a.PrepareCompaction = func(source turnloop.CompactionSource) error {
		var err error
		revision, err = s.beginRootCompaction(s.sessionID, source)
		return err
	}
	a.CommitCompaction = func(commit turnloop.CompactionCommit) error {
		return s.commitRootCompaction(s.sessionID, revision, commit, nil)
	}
	var compacted, failures int
	result := a.Run(t.Context(), history, "system", func(event turnloop.AgentEvent) {
		switch event.Type {
		case "context_compacted":
			compacted++
		case "context_compaction_failed":
			failures++
		}
	}, nil, s.sessionID, nil)
	if a.RunFailure() != nil || compacted != 1 || failures != 0 || extractions.Load() != 1 || continuations.Load() != 1 {
		t.Fatalf("automatic compaction did not continue: failure=%v commits=%d failures=%d extractions=%d continuations=%d", a.RunFailure(), compacted, failures, extractions.Load(), continuations.Load())
	}
	if len(result) == 0 || result[len(result)-1].ContentString() != "continued after checkpoint" {
		t.Fatal("run did not complete its normal response after compaction")
	}
	if s.contextGeneration != 8 {
		t.Fatalf("compaction generation=%d, want 8", s.contextGeneration)
	}
	for _, message := range s.activeContext {
		if message.InternalID == history[len(history)-3].InternalID || len(message.ProviderItems) != 0 {
			t.Fatal("old replay survived in the active checkpoint")
		}
	}
	var archived []byte
	if err := s.db.QueryRow(`SELECT messages_json FROM agent_context_generations WHERE session_id=? AND agent_id=? AND generation=7`, s.sessionID, s.sessionID).Scan(&archived); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(archived, adaptiveMessageBytes(t, history)) {
		t.Fatal("previous generation lost exact source or signed replay")
	}
	after, err := sessiondb.LoadMessagesWithMeta(s.db)
	if err != nil || !bytes.Equal(adaptiveRowsBytes(t, before), adaptiveRowsBytes(t, after)) {
		t.Fatal("compaction changed the immutable transcript")
	}
	activeBytes := adaptiveMessageBytes(t, s.activeContext)
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := sessiondb.OpenAndMigrate(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	resumed, exists, err := sessiondb.LoadContextState(reopened, s.sessionID, s.sessionID)
	if err != nil || !exists || resumed.Generation != 8 || !bytes.Equal(activeBytes, adaptiveMessageBytes(t, resumed.Messages)) || continuations.Load() != 1 {
		t.Fatalf("passive resume changed context or replayed a request: exists=%t err=%v", exists, err)
	}
}

func adaptiveRowsBytes(t *testing.T, rows []sessiondb.MessageWithMeta) []byte {
	t.Helper()
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
