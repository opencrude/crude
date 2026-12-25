package pdfdoc

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/draw"
	_ "image/jpeg" // a page with photographs arrives as JPEG
	_ "image/png"
)

// Remote reports that documents open only from a RemoteSource.
const Remote = true

// Document is an open PDF. The engine is on the core's computer.
type Document struct{ *Snapshot }

// Snapshot holds page metadata that another view can reuse.
type Snapshot struct {
	src               *RemoteSource
	version, password string
	info              Info
}

// View opens another independent view of a retained snapshot.
func (s *Snapshot) View() *Document { return &Document{Snapshot: s} }

// SetCacheDir has no effect in a browser.
func SetCacheDir(string) {}

// Workers returns how many calls can run at the same time.
func Workers() int { return 3 }

// Warm has nothing to prepare in a browser.
func Warm(context.Context) error { return nil }

// Open reads the document's pages and outline.
func Open(ctx context.Context, src Source, password string) (*Document, error) {
	return OpenPreview(ctx, src, password)
}

// OpenPreview reads enough metadata to display the first viewport.
func OpenPreview(ctx context.Context, src Source, password string) (*Document, error) {
	remote, ok := src.(*RemoteSource)
	if !ok {
		return nil, ErrEngine
	}
	answer, _, err := remote.Ask(ctx, Question{Part: "open", Password: password})
	if err != nil {
		return nil, err
	}
	if answer.Info == nil {
		return nil, ErrDamaged
	}
	return (&Snapshot{src: remote, version: answer.Version, password: password, info: *answer.Info}).View(), nil
}

func (d *Document) ask(ctx context.Context, q Question) (Answer, []byte, error) {
	q.Version, q.Password = d.version, d.password
	return d.src.Ask(ctx, q)
}

// Info returns the document's pages, title and outline.
func (d *Document) Info() Info { return d.info }

// Close has nothing to release: the core closes a document that rests.
func (d *Document) Close() {}

// ReadOutline returns the complete outline.
func (d *Document) ReadOutline(ctx context.Context) ([]OutlineItem, error) {
	if !d.info.MoreOutline {
		return d.info.Outline, nil
	}
	answer, _, err := d.ask(ctx, Question{Part: "outline"})
	return answer.Outline, err
}

// Measure reads the sizes and labels of the pages from start to end.
func (d *Document) Measure(ctx context.Context, start, end int) ([]Page, error) {
	answer, _, err := d.ask(ctx, Question{Part: "measure", Page: start, End: end})
	if err == nil && len(answer.Pages) != end-start {
		err = ErrDamaged
	}
	return answer.Pages, err
}

// FindLabel looks up a printed page label.
func (d *Document) FindLabel(ctx context.Context, name string) (int, error) {
	answer, _, err := d.ask(ctx, Question{Part: "label", Label: name})
	if err != nil {
		return -1, err
	}
	return answer.Page, nil
}

// Render draws the part clip of a page at scale pixels per point into dst at
// point at.
func (d *Document) Render(ctx context.Context, page int, scale float64, clip image.Rectangle, dst *image.RGBA, at image.Point) error {
	if clip.Empty() || dst == nil {
		return errors.New("bad render request")
	}
	_, data, err := d.ask(ctx, Question{Part: "render", Page: page, Scale: scale, Clip: clip})
	if err != nil {
		return err
	}
	picture, _, err := image.Decode(bytes.NewReader(data))
	if err != nil || picture.Bounds().Size() != clip.Size() {
		return ErrDamaged
	}
	draw.Draw(dst, image.Rectangle{Min: at, Max: at.Add(clip.Size())}, picture, picture.Bounds().Min, draw.Src)
	return nil
}

// Images returns the boxes of a page's raster images.
func (d *Document) Images(ctx context.Context, page int) ([]Box, error) {
	answer, _, err := d.ask(ctx, Question{Part: "images", Page: page})
	return answer.Images, err
}

// Text returns a page's text with the box of each rune.
func (d *Document) Text(ctx context.Context, page int) (*PageText, error) {
	answer, _, err := d.ask(ctx, Question{Part: "text", Page: page})
	if err != nil {
		return nil, err
	}
	return answer.PageText()
}

// Plain returns a page's text.
func (d *Document) Plain(ctx context.Context, page int) (string, error) {
	answer, _, err := d.ask(ctx, Question{Part: "plain", Page: page})
	return answer.Text, err
}
