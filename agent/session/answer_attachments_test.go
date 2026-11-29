package session

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/agent/tools"
	"crude/types/attachment"
)

// A question answer's attachments arrive with the prompt-attachment reader.
// Media that the asking model cannot take, or an attachment that is gone,
// becomes a note in place: the answer still reaches the model and the run
// does not stop.
func TestAnswerAttachmentsDegradeToNotesInsteadOfFailing(t *testing.T) {
	dir := t.TempDir()
	database, err := openTestRefDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.Exec(`INSERT INTO sessions (id, project_path, project_name, created_at) VALUES (?, ?, ?, 0)`, "s", dir, "test"); err != nil {
		t.Fatal(err)
	}
	text := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(text, []byte("ANSWER_TEXT_MARKER"), 0o600); err != nil {
		t.Fatal(err)
	}
	png := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(png, mediaPNG.content, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []sessiondb.Reference{
		{ID: "ref-text", SessionID: "s", Kind: sessiondb.KindSelectedFile, Label: "[File1]", FilePath: text},
		{ID: "ref-image", SessionID: "s", Kind: sessiondb.KindPastedImage, Label: "[Image1]", Mime: "image/png", FilePath: png},
	} {
		if err := sessiondb.InsertPromptReference(database, ref); err != nil {
			t.Fatal(err)
		}
	}
	s := &Session{db: database, sessionID: "s"}
	noImages := &tools.MediaReadPolicy{Model: "text-model", Standard: "openai", Modalities: []string{}}

	parts := s.answerAttachments(context.Background(), []string{"ref-text", "ref-image"}, noImages)
	var rendered strings.Builder
	for _, part := range parts {
		if part.Type != "text" {
			t.Fatalf("a model without image input received a %s part", part.Type)
		}
		rendered.WriteString(part.Text)
	}
	if !strings.Contains(rendered.String(), "ANSWER_TEXT_MARKER") || !strings.Contains(rendered.String(), "<unavailable_attachment") {
		t.Fatalf("text was lost or the refused image has no note:\n%s", rendered.String())
	}

	images := &tools.MediaReadPolicy{Model: "vision-model", Standard: "openai", Modalities: []string{"image"}}
	sawImage := false
	for _, part := range s.answerAttachments(context.Background(), []string{"ref-image"}, images) {
		sawImage = sawImage || part.Type == "image_url"
	}
	if !sawImage {
		t.Fatal("a model with image input did not receive the image")
	}

	missing := s.answerAttachments(context.Background(), []string{"ref-gone"}, images)
	if len(missing) != 1 || !strings.Contains(missing[0].Text, "<unavailable_attachment") {
		t.Fatalf("a missing attachment did not become a note: %+v", missing)
	}
}

// The attachments of a question answer are named by their labels for the
// transcript, and the persisted result row keeps those spans, so a reopened
// session opens them as the live one does.
func TestAnswerReferencesSurviveIntoTheTranscriptRow(t *testing.T) {
	dir := t.TempDir()
	database, err := openTestRefDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.Exec(`INSERT INTO sessions (id, project_path, project_name, created_at) VALUES (?, ?, ?, 0)`, "s", dir, "test"); err != nil {
		t.Fatal(err)
	}
	png := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(png, mediaPNG.content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sessiondb.InsertPromptReference(database, sessiondb.Reference{ID: "ref-image", SessionID: "s", Kind: sessiondb.KindPastedImage, Label: "[Pasted IMG1]", Mime: "image/png", FilePath: png}); err != nil {
		t.Fatal(err)
	}
	s := &Session{db: database, sessionID: "s"}
	targets := s.answerReferences([]string{"ref-image", "ref-gone"})
	if len(targets) != 1 || targets[0].ReferenceID != "ref-image" || targets[0].Label != "[Pasted IMG1]" {
		t.Fatalf("answer references = %+v", targets)
	}

	content := "Q1: Which window?\nA1: this one [Pasted IMG1]"
	message := provider.ChatMessage{Role: "tool", ToolCallID: "call", Content: provider.TextContent(content),
		Attachments: attachment.Locate(content, targets)}
	message.DisplayContent = content
	meta := canonicalizeDisplayMeta(message, sessiondb.DisplayMeta{ToolName: "question"}, "", 0, time.Now())
	if len(meta.Snapshots) != 1 {
		t.Fatalf("snapshots = %+v", meta.Snapshots)
	}
	row := meta.Snapshots[0]
	if len(row.Attachments) != 1 || !row.Attachments[0].Valid(row.Content) || row.Attachments[0].ReferenceID != "ref-image" {
		t.Fatalf("the persisted row lost the attachment: %+v", row.Attachments)
	}
}
