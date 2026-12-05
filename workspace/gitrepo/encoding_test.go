package gitrepo

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-git/v5"

	"crude/text/textencoding"
)

func TestEncodedGitComparisonGutterAndHunkStageKeepOriginalBytes(t *testing.T) {
	_, wt, service, root := reviewRepository(t, true)
	before, err := textencoding.EncodeText([]byte("one\ntwo\nthree\n"), textencoding.UTF16LE)
	if err != nil {
		t.Fatal(err)
	}
	after, err := textencoding.EncodeText([]byte("ONE\ntwo\nTHREE\n"), textencoding.UTF16LE)
	if err != nil {
		t.Fatal(err)
	}
	reviewWrite(t, root, "encoded.txt", string(before))
	if _, err := wt.Add("encoded.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := wt.Commit("encoded source", &git.CommitOptions{}); err != nil {
		t.Fatal(err)
	}
	reviewWrite(t, root, "encoded.txt", string(after))
	comparison := reviewCompare(t, service, "encoded.txt", AreaWorking)
	// Semantic control uses JSON as well as the binary core transport. This
	// round trip must not replace non-UTF-8 bytes with U+FFFD.
	wire, err := json.Marshal(comparison)
	if err != nil {
		t.Fatal(err)
	}
	var transported Comparison
	if err := json.Unmarshal(wire, &transported); err != nil {
		t.Fatal(err)
	}
	comparison = transported
	if comparison.Binary || !bytes.Equal(comparison.Before, before) || !bytes.Equal(comparison.After, after) {
		t.Fatal("comparison discarded exact encoded bytes")
	}
	b, a, be, ae, err := comparison.TextVersions()
	if err != nil || b != "one\ntwo\nthree\n" || a != "ONE\ntwo\nTHREE\n" || be != textencoding.UTF16LE || ae != be {
		t.Fatalf("comparison text = %q %q %q %q %v", b, a, be, ae, err)
	}
	annotation, err := service.AnnotateFile(t.Context(), filepath.Join(root, "encoded.txt"), a)
	if err != nil || annotation.HeadContent != b || len(annotation.Hunks) != 2 {
		t.Fatalf("gutter baseline was not decoded: %+v %v", annotation, err)
	}
	if err := service.StageHunk(t.Context(), comparison, HunkRange{OldStart: 0, OldEnd: 1, NewStart: 0, NewEnd: 1}); err != nil {
		t.Fatal(err)
	}
	index, err := gitStdout(t.Context(), root, nil, "show", ":encoded.txt")
	want, encodeErr := textencoding.EncodeText([]byte("ONE\ntwo\nthree\n"), textencoding.UTF16LE)
	if encodeErr != nil {
		t.Fatal(encodeErr)
	}
	if err != nil || !bytes.Equal(index, want) {
		t.Fatalf("staged wrong bytes: %x %v", index, err)
	}
	actual, err := os.ReadFile(filepath.Join(root, "encoded.txt"))
	if err != nil || !bytes.Equal(actual, after) {
		t.Fatal("hunk staging changed the working file")
	}
}
