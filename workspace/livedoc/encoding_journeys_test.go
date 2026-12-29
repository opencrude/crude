package livedoc

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"crude/text/textencoding"
	"crude/workspace/document"
)

func encodedFixture(t *testing.T, text string, encoding textencoding.Encoding) []byte {
	t.Helper()
	raw, err := textencoding.EncodeText([]byte(text), encoding)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestEncodedExecutionBaselineIntegrationAndUndo(t *testing.T) {
	t.Parallel()
	for _, encodingOnly := range []bool{false, true} {
		name := "text"
		if encodingOnly {
			name = "encoding-only"
		}
		t.Run(name, func(t *testing.T) {
			s, _, root := executionFixture(t)
			before := encodedFixture(t, "one\ntwo\nthree\n", textencoding.UTF16BE)
			executionPut(t, root, "live.txt", string(before))
			owner := document.Owner{ClientID: "human", Epoch: 1}
			snap, err := s.documents.Open(owner, "live.txt")
			if err != nil {
				t.Fatal(err)
			}
			c := executionCreate(t, s)
			baseline, err := os.ReadFile(filepath.Join(c.Root, "live.txt"))
			if err != nil || !bytes.Equal(baseline, before) {
				t.Fatalf("execution baseline transcoded the document: %x %v", baseline, err)
			}
			proposed, want := "one\ntwo\nthree\n", "one\ntwo\nthree\n"
			if !encodingOnly {
				proposed, want = "one\nTWO\nthree\n", "ONE\nTWO\nthree\n"
				documentEdit(t, s.documents, owner, snap.ID, "later", snap.Revision, 0, 3, "ONE")
			}
			executionPut(t, c.Root, "live.txt", string(encodedFixture(t, proposed, textencoding.UTF8BOM)))
			plan := executionReview(t, s, c.ID)
			receipt, err := s.Apply(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			after := documentText(t, s.documents, snap.ID, want)
			if after.Encoding != textencoding.UTF8BOM || after.SavedEncoding != textencoding.UTF16BE || !after.Dirty {
				t.Fatalf("integration lost an unsaved encoding change: %+v", after)
			}
			if _, err := s.Undo(t.Context(), receipt.OperationID); err != nil {
				t.Fatal(err)
			}
			want = "one\ntwo\nthree\n"
			if !encodingOnly {
				want = "ONE\ntwo\nthree\n"
			}
			undone := documentText(t, s.documents, snap.ID, want)
			if undone.Encoding != textencoding.UTF16BE || encodingOnly && undone.Dirty {
				t.Fatalf("undo lost encoding/savepoint: %+v", undone)
			}
			actual, err := os.ReadFile(filepath.Join(root, "live.txt"))
			if err != nil || !bytes.Equal(actual, before) {
				t.Fatal("accepted document integration wrote the disk file")
			}
		})
	}
}
