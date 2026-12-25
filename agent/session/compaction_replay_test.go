package session

import (
	"bytes"
	"context"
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
	"time"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/agent/turnloop"
	"crude/internal/providersim"
	"crude/types/accounting"
	"crude/workspace/commandrun"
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
	script := "test " + strings.Repeat("module/fixture ", 250) + "archived-target"
	jobs := commandrun.New()
	t.Cleanup(jobs.CloseAndWait)
	settled := make(chan commandrun.Info, 1)
	jobs.SetSettleObserver(func(job commandrun.Info) { settled <- job })
	job, err := jobs.StartTask(t.Context(), "check", script, "/repo", func(_ context.Context, out commandrun.TaskOutput) error {
		_, err := out.Write([]byte("verification complete"))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case info := <-settled:
		jobs.NoteSettleNoticeOutput(info.Handle, info.PID, info.StartedAt, info.OutputBytes)
	case <-time.After(5 * time.Second):
		t.Fatal("command did not finish")
	}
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
		if strings.Contains(text, script) || !strings.Contains(text, "history.transcript") || !strings.Contains(text, `"settled_commands":1`) {
			t.Error("continuation replayed the old script or lost the reference to it")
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
	args, _ := json.Marshal(map[string]string{"command": script, "handle": job.Handle})
	history[1].ToolCalls = []provider.ToolCall{{ID: "check", Type: "function", Function: provider.FunctionCall{
		Name: "async_execute_command", Arguments: string(args),
	}}}
	resultMsg := provider.NewTextMessage("tool", FormatCommandStart(job))
	resultMsg.ToolCallID = "check"
	history = slices.Insert(history, 2, resultMsg)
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
	a.AsyncMgr = jobs
	a.MaxOutputTokens, a.ContextCompactionPercent = 2048, 20
	a.CompactionProvider, err = s.cfg.providerForCategory(s.cfg.CategoryConfig(CategoryErrand))
	if err != nil {
		t.Fatal(err)
	}
	a.CompactionMaxOutput = 2048
	var revision uint64
	var sourceBytes []byte
	a.PrepareCompaction = func(source turnloop.CompactionSource) error {
		// The command owner adds one fresh handoff at run entry. The entire
		// earlier source, including signed replay, must still be its prefix.
		if len(source.Messages) != len(history)+1 || source.Messages[len(history)].Origin != provider.OriginRuntimeContext ||
			!bytes.Equal(adaptiveMessageBytes(t, source.Messages[:len(history)]), adaptiveMessageBytes(t, history)) {
			t.Fatal("run entry changed the original history")
		}
		sourceBytes = adaptiveMessageBytes(t, source.Messages)
		var err error
		revision, err = s.beginRootCompaction(s.sessionID, source)
		return err
	}
	a.CommitCompaction = func(commit turnloop.CompactionCommit) error {
		return s.commitRootCompaction(s.sessionID, revision, commit, nil)
	}
	var compacted, failures int
	var liveAudit string
	result := a.Run(t.Context(), history, "system", func(event turnloop.AgentEvent) {
		switch event.Type {
		case "context_compacted":
			compacted++
			liveAudit, _ = event.Data.(map[string]any)["audit"].(string)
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
	if !bytes.Equal(archived, sourceBytes) {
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
	entries, _, err := sessiondb.InspectTranscript(t.Context(), reopened, s.sessionID, s.sessionID,
		sessiondb.TranscriptQuery{Query: job.Handle, Limit: 5, MaxBytes: 8192})
	call := slices.IndexFunc(entries, func(e sessiondb.TranscriptEntry) bool {
		return e.Role == "assistant" && strings.Contains(e.Text, job.Handle)
	})
	if err != nil || call < 0 {
		t.Fatalf("cannot recall the original command by handle after reopening: %v", err)
	}
	// A search page is centered around the handle, which follows the
	// script. Read the preceding bytes of that exact call by message ID.
	entry := entries[call]
	full, _, err := sessiondb.InspectTranscript(t.Context(), reopened, s.sessionID, s.sessionID,
		sessiondb.TranscriptQuery{MessageID: entry.ID, Offset: max(0, entry.TextBytes-8192), Limit: 1, MaxBytes: 8192})
	if err != nil || len(full) != 1 || !strings.Contains(full[0].Text, script) {
		t.Fatalf("lost the command body after reopening: %v", err)
	}
	var stored string
	if err := reopened.QueryRow(`SELECT audit FROM context_compactions WHERE state='completed'`).Scan(&stored); err != nil || stored == "" || stored != liveAudit {
		t.Fatalf("checkpoint audit missing or differs from live event: %q, %v", stored, err)
	}
	var audit accounting.CompactionAudit
	if err := json.Unmarshal([]byte(stored), &audit); err != nil || audit.ConfiguredPercent != 20 || audit.Reason != "context reached the configured 20%" {
		t.Fatalf("wrong trigger: %s (%v)", stored, err)
	}
	records, err := sessiondb.ListCompactionRecords(reopened, s.sessionID, s.sessionID)
	if err != nil || len(records) != 1 || records[0].Audit != stored || records[0].AfterTokens != audit.Total() ||
		audit.AnsweredTokens == 0 || audit.PendingTokens == 0 || audit.RuntimeTokens == 0 || audit.SummaryTokens == 0 ||
		audit.SettledCommands != 1 || audit.WorkTokens == 0 || strings.Contains(stored, "archived-target") {
		t.Fatalf("incomplete or inconsistent audit: %+v, %v", records, err)
	}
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
