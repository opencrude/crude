package session

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"crude/agent/sessiondb"
	"crude/agent/sessionimport"
)

// readFixture reads a session that an agent wrote, from the importer's
// fixtures.
func readFixture(t *testing.T, source string) *sessionimport.Session {
	t.Helper()
	record, _ := readFixtureAt(t, source)
	return record
}

// readFixtureAt is readFixture that also returns the folder of the copy
// that it read.
func readFixtureAt(t *testing.T, source string) (*sessionimport.Session, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS(filepath.Join("..", "sessionimport", "testdata", source))); err != nil {
		t.Fatal(err)
	}
	catalog := sessionimport.NewCatalog(sessionimport.Environment{Home: filepath.Join(root, "home"), GOOS: "linux", Getenv: func(string) string { return "" }})
	page, err := catalog.Page(context.Background(), sessionimport.Query{Sources: []string{source}})
	if err != nil || len(page.Entries) == 0 {
		t.Fatalf("listing %v %+v", err, page)
	}
	// The fixture's main session is the one with the most messages.
	var best *sessionimport.Session
	for _, entry := range page.Entries {
		record, err := catalog.Read(context.Background(), entry)
		if err != nil {
			t.Fatal(err)
		}
		if best == nil || len(record.Messages) > len(best.Messages) {
			best = record
		}
	}
	return best, root
}

func importFixture(t *testing.T, record *sessionimport.Session, dir string, again bool) (string, error) {
	t.Helper()
	return ImportHistory(context.Background(), testConfig(), t.TempDir(), dir, t.TempDir(), record, HistoryDigest(record), again)
}

func TestImportedHistoryKeepsItsSourceWhole(t *testing.T) {
	record := readFixture(t, "codex")
	dir := t.TempDir()
	id, err := importFixture(t, record, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := ResumeSessionWithDir(filepath.Join(dir, id+".db"), testConfig(), t.TempDir(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(resumed.Close)
	rows := resumed.MessagesWithMeta()
	var roles []string
	output, image := 0, false
	for _, row := range rows {
		roles = append(roles, row.Msg.Role)
		switch row.Msg.Role {
		case "assistant":
			if row.Meta.ModelID != "stub-model" || row.Meta.ProviderID != "stub" || row.Meta.AccountID != "" {
				t.Errorf("assistant names %q %q %q, want the source's provider and model and no Crude account", row.Meta.ProviderID, row.Meta.ModelID, row.Meta.AccountID)
			}
			for _, call := range row.Msg.ToolCalls {
				if !strings.Contains(call.Function.Arguments, `"tool":"exec_command"`) || !strings.Contains(call.Function.Arguments, "THEEND") {
					t.Errorf("tool call lost the source tool name or input: %s", call.Function.Arguments)
				}
			}
		case "tool":
			if text := row.Msg.Content.String(); len(text) > output {
				output = len(text)
				if !strings.HasSuffix(text, "THEEND") {
					t.Errorf("the tool output was cut")
				}
			}
		case "user":
			for _, part := range row.Msg.Content.Parts() {
				if part.Type == "image" && bytes.HasPrefix(part.Data, []byte("\x89PNG")) {
					image = true
				}
			}
		}
		if row.CreatedAt == 0 {
			t.Errorf("row %s lost its source time", row.Msg.InternalID)
		}
	}
	if strings.Join(roles, ",") != "user,assistant,tool,assistant,user,assistant" {
		t.Errorf("roles %v", roles)
	}
	if output != 65536 || !image {
		t.Errorf("output %d bytes, image %v", output, image)
	}
	source, ok, err := sessiondb.LoadImported(context.Background(), resumed.DB())
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if source.Source != "codex" || source.SourceName != "Codex" || source.SourceSessionID != record.ID || source.CreatedAt != record.Created.UnixNano() {
		t.Errorf("source %+v", source)
	}
	saved, err := sessiondb.LoadImportedRecord(context.Background(), resumed.DB())
	if err != nil {
		t.Fatal(err)
	}
	var back sessionimport.Session
	if err := json.Unmarshal(saved, &back); err != nil {
		t.Fatal(err)
	}
	if HistoryDigest(&back) != HistoryDigest(record) {
		t.Error("the saved source record differs from what was read")
	}
	links, err := sessiondb.LoadImportedMessages(context.Background(), resumed.DB())
	if err != nil || len(links) != len(rows) {
		t.Fatalf("links %d of %d rows: %v", len(links), len(rows), err)
	}
	for i, link := range links {
		if link.InternalID != rows[i].Msg.InternalID {
			t.Errorf("link %d names %s, row is %s", i, link.InternalID, rows[i].Msg.InternalID)
		}
	}
	if leftovers, _ := filepath.Glob(filepath.Join(dir, importStaging+"*")); len(leftovers) > 0 {
		t.Errorf("staging left behind: %v", leftovers)
	}
}

func TestEveryFixtureImports(t *testing.T) {
	for _, source := range []string{"claude-code", "codex", "cursor", "droid", "gemini-cli", "kimi", "opencode", "pi"} {
		t.Run(source, func(t *testing.T) {
			record, root := readFixtureAt(t, source)
			dir := t.TempDir()
			id, err := importFixture(t, record, dir, false)
			if err != nil {
				t.Fatal(err)
			}
			// The saved session does not depend on the agent's files.
			if err := os.RemoveAll(root); err != nil {
				t.Fatal(err)
			}
			resumed, err := ResumeSessionWithDir(filepath.Join(dir, id+".db"), testConfig(), t.TempDir(), dir)
			if err != nil {
				t.Fatal(err)
			}
			defer resumed.Close()
			calls, results := map[string]bool{}, map[string]bool{}
			for _, row := range resumed.MessagesWithMeta() {
				for _, call := range row.Msg.ToolCalls {
					calls[call.ID] = true
				}
				if row.Msg.Role == "tool" {
					results[row.Msg.ToolCallID] = true
				}
			}
			if len(calls) == 0 || len(calls) != len(results) {
				t.Fatalf("%d tool calls, %d results", len(calls), len(results))
			}
			// Tool output and images are byte for byte the source's.
			sourceOutput, sourceImages := "", 0
			for _, m := range record.Messages {
				for _, p := range m.Parts {
					if p.Kind == sessionimport.PartToolResult && len(p.Text) > len(sourceOutput) {
						sourceOutput = p.Text
					}
					if p.Kind == sessionimport.PartImage {
						sourceImages++
					}
				}
			}
			savedOutput, savedImages := "", 0
			for _, row := range resumed.MessagesWithMeta() {
				if text := row.Msg.Content.String(); row.Msg.Role == "tool" && len(text) > len(savedOutput) {
					savedOutput = text
				}
				for _, part := range row.Msg.Content.Parts() {
					if part.Type == "image" && len(part.Data) > 0 {
						savedImages++
					}
				}
			}
			if savedOutput != sourceOutput {
				t.Errorf("saved output %d bytes, source %d bytes", len(savedOutput), len(sourceOutput))
			}
			if savedImages != sourceImages {
				t.Errorf("saved images %d, source %d", savedImages, sourceImages)
			}
			for id := range calls {
				if !results[id] {
					t.Errorf("tool call %s has no result", id)
				}
			}
		})
	}
}

func TestARepeatedImportMakesNoSecondSession(t *testing.T) {
	record := readFixture(t, "pi")
	dir := t.TempDir()
	first, err := importFixture(t, record, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = importFixture(t, record, dir, false)
	var held *HistoryImported
	if !errors.As(err, &held) || held.Session != first || held.Changed {
		t.Fatalf("repeat import: %v", err)
	}
	if found, _, ok := FindImportedHistory(dir, "pi", record.ID); !ok || found != first {
		t.Fatalf("find %q %v", found, ok)
	}
	changed := *record
	changed.Messages = append(append([]sessionimport.Message{}, record.Messages...), sessionimport.Message{Role: sessionimport.RoleUser, Parts: []sessionimport.Part{{Kind: sessionimport.PartText, Text: "More"}}})
	_, err = importFixture(t, &changed, dir, false)
	if !errors.As(err, &held) || !held.Changed {
		t.Fatalf("changed source: %v", err)
	}
	second, err := importFixture(t, &changed, dir, true)
	if err != nil || second == first {
		t.Fatalf("import again: %q %v", second, err)
	}
	if err := ForgetImportedHistory(dir, second); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := FindImportedHistory(dir, "pi", record.ID); ok {
		t.Fatal("a forgotten import is still recorded")
	}
}

func TestConcurrentImportsMakeOneSession(t *testing.T) {
	record := readFixture(t, "gemini-cli")
	dir := t.TempDir()
	var wg sync.WaitGroup
	ids := make([]string, 4)
	errs := make([]error, 4)
	for i := range ids {
		wg.Go(func() {
			ids[i], errs[i] = ImportHistory(context.Background(), testConfig(), t.TempDir(), dir, t.TempDir(), record, HistoryDigest(record), false)
		})
	}
	wg.Wait()
	made := 0
	for i := range ids {
		var held *HistoryImported
		switch {
		case errs[i] == nil:
			made++
		case errors.As(errs[i], &held):
		default:
			t.Fatal(errs[i])
		}
	}
	dbs, _ := filepath.Glob(filepath.Join(dir, "*.db"))
	if made != 1 || len(dbs) != 1 {
		t.Fatalf("%d imports made %d sessions", made, len(dbs))
	}
}

func TestAChangedOrCancelledImportLeavesNothing(t *testing.T) {
	record := readFixture(t, "kimi")
	dir := t.TempDir()
	if _, err := ImportHistory(context.Background(), testConfig(), t.TempDir(), dir, t.TempDir(), record, "other digest", false); !errors.Is(err, ErrHistoryChanged) {
		t.Fatalf("stale preview: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ImportHistory(ctx, testConfig(), t.TempDir(), dir, t.TempDir(), record, HistoryDigest(record), false); err == nil {
		t.Fatal("a cancelled import succeeded")
	}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".db") || strings.HasPrefix(entry.Name(), importStaging) {
			t.Errorf("left behind: %s", entry.Name())
		}
	}
	if _, _, ok := FindImportedHistory(dir, "kimi", record.ID); ok {
		t.Fatal("a failed import is recorded")
	}
}

// A crash after the session was moved into place, before the record was
// finished, is finished by the next import instead of making a second
// session.
func TestAnInterruptedImportIsFinishedOnRetry(t *testing.T) {
	record := readFixture(t, "droid")
	dir := t.TempDir()
	id, err := importFixture(t, record, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := readImportLedger(dir)
	if err != nil {
		t.Fatal(err)
	}
	key := importKey(record.Source, record.ID)
	entry := ledger.Entries[key]
	entry.Pending = true
	ledger.Entries[key] = entry
	if err := writeImportLedger(dir, ledger); err != nil {
		t.Fatal(err)
	}
	_, err = importFixture(t, record, dir, false)
	var held *HistoryImported
	if !errors.As(err, &held) || held.Session != id {
		t.Fatalf("retry: %v", err)
	}
	if found, _, ok := FindImportedHistory(dir, record.Source, record.ID); !ok || found != id {
		t.Fatal("the retry did not finish the record")
	}
}

func TestAMessageWithoutASourceTimeIsMarkedUnknown(t *testing.T) {
	record := &sessionimport.Session{Source: "pi", ID: "untimed", Messages: []sessionimport.Message{
		{Role: sessionimport.RoleUser, Parts: []sessionimport.Part{{Kind: sessionimport.PartText, Text: "When?"}}},
		{Role: sessionimport.RoleAssistant, Model: "m", Parts: []sessionimport.Part{{Kind: sessionimport.PartText, Text: "Unknown."}}},
	}}
	dir := t.TempDir()
	id, err := importFixture(t, record, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := ResumeSessionWithDir(filepath.Join(dir, id+".db"), testConfig(), t.TempDir(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	links, err := sessiondb.LoadImportedMessages(context.Background(), resumed.DB())
	if err != nil || len(links) != 2 {
		t.Fatal(links, err)
	}
	for _, link := range links {
		if link.TimeKnown {
			t.Errorf("message %s claims a time that the source did not record", link.InternalID)
		}
	}
	source, _, _ := sessiondb.LoadImported(context.Background(), resumed.DB())
	if source.CreatedAt != 0 || source.UpdatedAt != 0 {
		t.Errorf("the session claims times that the source did not record: %+v", source)
	}
}

// A session that an agent replays over ACP keeps, after a restart, the two
// user messages that it streamed back to back, the image of the second one,
// a tool result of 65,536 bytes, and the raw output beside the shown text.
// The record is the one that the ACP replay recorder makes of the replay in
// the harness test TestAReplayedSessionKeepsEverythingTheAgentSent.
func TestAReplayedSessionKeepsItsMessagesAfterARestart(t *testing.T) {
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")
	big := strings.Repeat("x", 65530) + "THEEND"
	evidence := json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"big-1","rawOutput":{"metadata":{"exit":0},"output":"` + big + `"}}`)
	record := &sessionimport.Session{Source: "acp:opencode", SourceName: "OpenCode", ID: "ses_1", Workspace: "/work", Messages: []sessionimport.Message{
		{ID: "u1", Role: sessionimport.RoleUser, Parts: []sessionimport.Part{{Kind: sessionimport.PartText, Text: "First."}}},
		{ID: "u2", Role: sessionimport.RoleUser, Parts: []sessionimport.Part{{Kind: sessionimport.PartText, Text: "Second."}, {Kind: sessionimport.PartImage, MimeType: "image/png", Data: png}}},
		{ID: "a1", Role: sessionimport.RoleAssistant, Parts: []sessionimport.Part{{Kind: sessionimport.PartText, Text: "Reading it."}, {Kind: sessionimport.PartToolCall, ToolID: "big-1", ToolName: "execute", Name: "Print the file", Input: json.RawMessage(`{"command":"cat big.txt"}`)}}},
		{Role: sessionimport.RoleTool, Raw: []json.RawMessage{evidence}, Parts: []sessionimport.Part{{Kind: sessionimport.PartToolResult, ToolID: "big-1", ToolName: "execute", Text: big, Shown: "Printed big.txt"}}},
		{ID: "a2", Role: sessionimport.RoleAssistant, Parts: []sessionimport.Part{{Kind: sessionimport.PartText, Text: "Done."}}},
	}}
	dir := t.TempDir()
	id, err := importFixture(t, record, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := ResumeSessionWithDir(filepath.Join(dir, id+".db"), testConfig(), t.TempDir(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(resumed.Close)
	rows := resumed.MessagesWithMeta()
	var shape []string
	for _, row := range rows {
		shape = append(shape, row.Msg.Role+":"+row.Msg.Content.String()[:min(len(row.Msg.Content.String()), 12)])
	}
	if len(rows) != 5 || rows[0].Msg.Content.String() != "First." || !strings.HasPrefix(rows[1].Msg.Content.String(), "Second.") {
		t.Fatalf("rows %q", shape)
	}
	image := false
	for _, part := range rows[1].Msg.Content.Parts() {
		image = image || (part.Type == "image" && bytes.Equal(part.Data, png))
	}
	if !image {
		t.Fatal("the image of the second user message is missing")
	}
	if out := rows[3].Msg.Content.String(); out != big {
		t.Fatalf("tool result %d bytes, want 65536", len(out))
	}
	saved, err := sessiondb.LoadImportedRecord(context.Background(), resumed.DB())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(saved, []byte(`"metadata":{"exit":0}`)) || !bytes.Contains(saved, []byte(`"id":"a1"`)) {
		t.Fatal("the saved record lost the raw output metadata or the message id")
	}
	links, err := sessiondb.LoadImportedMessages(context.Background(), resumed.DB())
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"u1", "u2", "a1", "", "a2"} {
		if links[i].SourceMessageID != want || links[i].TimeKnown {
			t.Fatalf("link %d %+v: want source id %q and an unknown time", i, links[i], want)
		}
	}
	source, _, _ := sessiondb.LoadImported(context.Background(), resumed.DB())
	if source.Source != "acp:opencode" || source.SourceName != "OpenCode" {
		t.Fatalf("source %+v", source)
	}
}
