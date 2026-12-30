package session

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"crude/agent/provider"
	"crude/agent/sessiondb"
)

// A screenshot goes to the model with its request. After a compaction in the
// same turn, after a restart and after the next compaction, the request names
// the captured file and does not carry the picture again.
func TestScreenshotIsSentOnceAcrossCompactions(t *testing.T) {
	j := newEpochJourneyWith(t, func(cfg *Config) {
		profile := cfg.Agents.Profiles[cfg.Agents.ActiveProfile]
		role := profile.Categories[CategoryDefault]
		role.ModelModalities = []string{provider.ModalityImage}
		profile.Categories[CategoryDefault] = role
	})
	seedCompactableTurn(t, j)
	path := filepath.Join(t.TempDir(), "Pasted-IMG1.png")
	if err := os.WriteFile(path, mediaPNG.content, 0o600); err != nil {
		t.Fatal(err)
	}
	ref := sessiondb.Reference{ID: "ref-screenshot", SessionID: j.sessionID, Kind: sessiondb.KindPastedImage, Label: "[Pasted IMG1]", Mime: "image/png", FilePath: path}
	if err := sessiondb.InsertPromptReference(j.db, ref); err != nil {
		t.Fatal(err)
	}
	sent := func(call epochCall) (picture, named bool) {
		t.Helper()
		for _, message := range call.Messages {
			for _, part := range message.Content.Parts() {
				picture = picture || part.ImageURL != nil && strings.Contains(part.ImageURL.URL, base64.StdEncoding.EncodeToString(mediaPNG.content))
				named = named || strings.Contains(part.Text, strconv.Quote(path)) && strings.Contains(part.Text, "Not attached again")
			}
		}
		return picture, named
	}
	if !j.owner.SubmitInput(provider.InputWithRefs("Make it look like [Pasted IMG1].", []string{ref.ID})) {
		t.Fatal("input not admitted")
	}
	call := j.next(t)
	if picture, named := sent(call); !picture || named {
		t.Fatalf("the first request has the picture=%t, a note=%t", picture, named)
	}
	compact := func(call epochCall) epochCall {
		t.Helper()
		if _, result := j.PrepareCompaction(j.owner.ID); result.OperationID == "" {
			t.Fatalf("compaction refused: %+v", result)
		}
		call.tool("list_directory", `{"path":"."}`)
		j.waitEvent(t, "the checkpoint", false, compactedEvent)
		return j.next(t)
	}
	call = compact(call)
	if picture, named := sent(call); picture || !named {
		t.Fatalf("after the compaction the request has the picture=%t, a note=%t", picture, named)
	}
	call = compact(call)
	if picture, named := sent(call); picture || !named {
		t.Fatalf("after the second compaction the request has the picture=%t, a note=%t", picture, named)
	}
	call.answer("Interrupted answer.")
	waitTransitionTurn(t, j.sender, j.owner)
	j.reopen(t)
	call = j.start(t, "Go on.")
	if picture, _ := sent(call); picture {
		t.Fatal("the restart sent the picture again")
	}
	j.finish(t, call, "Done.")
}
