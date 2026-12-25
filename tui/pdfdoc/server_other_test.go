//go:build !js

package pdfdoc

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/draw"
	"testing"
)

// served returns a file whose engine answers over a Server, as a shell in a
// browser has it.
func served(server *Server, name string, file *fakeFile) *RemoteSource {
	return NewRemoteSource(func(ctx context.Context, question []byte) ([]byte, []byte, error) {
		return server.Answer(ctx, name, file.read, question)
	})
}

// A shell without an engine gets the same pages, text and links as one that
// has the file.
func TestServerAnswersAsTheDocumentDoes(t *testing.T) {
	var server Server
	file := &fakeFile{data: sample().Bytes(), version: "one"}
	src := served(&server, "sample.pdf", file)
	here := open(t, sample())
	first, _, err := src.Ask(t.Context(), Question{Part: "open"})
	if err != nil || first.Info == nil || first.Version != "one" {
		t.Fatalf("open: %+v: %v", first, err)
	}
	if first.Info.Title != here.Info().Title || len(first.Info.Pages) != 3 || first.Info.Pages[1] != here.Info().Pages[1] {
		t.Fatalf("info: %+v", first.Info)
	}
	clip := image.Rect(10, 600, 310, 790)
	want := image.NewRGBA(image.Rectangle{Max: clip.Size()})
	if err := here.Render(t.Context(), 0, 1, clip, want, image.Point{}); err != nil {
		t.Fatal(err)
	}
	_, data, err := src.Ask(t.Context(), Question{Part: "render", Version: "one", Scale: 1, Clip: clip})
	if err != nil {
		t.Fatal(err)
	}
	picture, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	got := image.NewRGBA(image.Rectangle{Max: clip.Size()})
	draw.Draw(got, got.Rect, picture, picture.Bounds().Min, draw.Src)
	if !bytes.Equal(got.Pix, want.Pix) {
		t.Fatal("the picture of the page is another one")
	}
	answer, _, err := src.Ask(t.Context(), Question{Part: "text", Version: "one"})
	if err != nil {
		t.Fatal(err)
	}
	text, err := answer.PageText()
	if err != nil {
		t.Fatal(err)
	}
	local, err := here.Text(t.Context(), 0)
	if err != nil || string(text.Text) != string(local.Text) || len(text.Links) != len(local.Links) {
		t.Fatalf("text: %q, links %d: %v", string(text.Text), len(text.Links), err)
	}
	for i, box := range text.Boxes {
		if b := local.Boxes[i]; box.Empty() != b.Empty() || max(b.X0-box.X0, box.X0-b.X0, b.Y1-box.Y1, box.Y1-b.Y1) > 0.01 {
			t.Fatalf("box %d: %+v, want %+v", i, box, b)
		}
	}
	// The file is another one now. The open version must not mix with it.
	file.data, file.version = sample().Bytes(), "two"
	server.docs = nil
	if _, _, err := src.Ask(t.Context(), Question{Part: "text", Version: "one"}); !errors.Is(err, ErrChanged) {
		t.Fatalf("a changed file: %v", err)
	}
	if again, _, err := src.Ask(t.Context(), Question{Part: "open"}); err != nil || again.Version != "two" {
		t.Fatalf("open again: %+v: %v", again, err)
	}
}

// Highlights and notes are kept only for a file whose version is known.
func TestRemoteSourceKnowsTheVersionOfTheFile(t *testing.T) {
	var server Server
	file := &fakeFile{data: sample().Bytes(), version: "one"}
	src := served(&server, "sample.pdf", file)
	if _, _, err := src.Ask(t.Context(), Question{Part: "open"}); err != nil || src.Version() != "one" {
		t.Fatalf("version %q after it opened: %v", src.Version(), err)
	}
	file.mu.Lock()
	file.version = "two"
	file.mu.Unlock()
	if now, err := src.ReadVersion(t.Context()); err != nil || now != "two" || len(server.docs) != 1 {
		t.Fatalf("version %q, %d documents: %v", now, len(server.docs), err)
	}
}

func TestServerKeepsFewDocuments(t *testing.T) {
	var server Server
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		file := &fakeFile{data: sample().Bytes(), version: name}
		if _, _, err := served(&server, name, file).Ask(t.Context(), Question{Part: "open"}); err != nil {
			t.Fatal(err)
		}
	}
	if len(server.docs) != serverDocuments {
		t.Fatalf("%d documents are open", len(server.docs))
	}
	broken := &fakeFile{data: []byte("this is not a PDF"), version: "x"}
	if _, _, err := served(&server, "broken", broken).Ask(t.Context(), Question{Part: "open"}); !errors.Is(err, ErrDamaged) {
		t.Fatalf("a damaged file: %v", err)
	}
	for key := range server.docs {
		if key.file == "broken" {
			t.Fatal("a file that does not open is kept")
		}
	}
}
