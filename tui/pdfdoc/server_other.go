//go:build !js

package pdfdoc

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"sync"
	"time"
)

const (
	// serverDocuments is how many documents a Server keeps open.
	serverDocuments = 6
	// serverIdle is how long a document stays open without a question.
	serverIdle = 3 * time.Minute
	// photoBytes is the size from which a picture is a photograph: JPEG is
	// then several times smaller.
	photoBytes = 256 << 10
)

// Server answers the questions of RemoteSource. It keeps the documents that
// were asked about open for a while.
type Server struct {
	mu   sync.Mutex
	docs map[servedKey]*servedDocument
}

type servedKey struct{ file, version, password string }

type servedDocument struct {
	open sync.Once
	doc  *Document
	err  error
	idle *time.Timer
	used time.Time
}

// Answer answers one question about the file that read reads.
func (s *Server) Answer(ctx context.Context, file string, read RangeReader, body []byte) (answer, picture []byte, err error) {
	var q Question
	if err := json.Unmarshal(body, &q); err != nil {
		return nil, nil, err
	}
	reply, picture, err := s.answer(ctx, file, read, q)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		reply = Answer{Error: errorName(err)}
	}
	answer, err = json.Marshal(reply)
	return answer, picture, err
}

func (s *Server) answer(ctx context.Context, file string, read RangeReader, q Question) (Answer, []byte, error) {
	if q.Part == "open" || q.Part == "version" {
		// A file can change while an older version is still open.
		_, _, version, err := read(ctx, 0, 1, "")
		if err != nil || q.Part == "version" {
			return Answer{Version: version}, nil, err
		}
		q.Version = version
	}
	doc, err := s.document(servedKey{file, q.Version, q.Password}, read)
	if err != nil {
		return Answer{}, nil, err
	}
	var out Answer
	switch q.Part {
	case "open":
		info := doc.Info()
		out.Info, out.Version = &info, q.Version
	case "outline":
		out.Outline, err = doc.ReadOutline(ctx)
	case "measure":
		out.Pages, err = doc.Measure(ctx, q.Page, q.End)
	case "label":
		out.Page, err = doc.FindLabel(ctx, q.Label)
	case "images":
		out.Images, err = doc.Images(ctx, q.Page)
	case "plain":
		out.Text, err = doc.Plain(ctx, q.Page)
	case "text":
		var text *PageText
		if text, err = doc.Text(ctx, q.Page); err == nil {
			out.Text, out.Boxes, out.Links = string(text.Text), packBoxes(text.Boxes), text.Links
		}
	case "render":
		if q.Clip.Empty() || q.Clip.Dx() > MaxBitmapPixels/q.Clip.Dy() {
			return Answer{}, nil, ErrDamaged
		}
		sheet := image.NewRGBA(image.Rectangle{Max: q.Clip.Size()})
		if err = doc.Render(ctx, q.Page, q.Scale, q.Clip, sheet, image.Point{}); err == nil {
			picture, err := encodeSheet(sheet)
			return out, picture, err
		}
	default:
		err = ErrDamaged
	}
	return out, nil, err
}

// document returns an open document of the version that the shell saw.
func (s *Server) document(key servedKey, read RangeReader) (*Document, error) {
	s.mu.Lock()
	if s.docs == nil {
		s.docs = make(map[servedKey]*servedDocument)
	}
	served := s.docs[key]
	if served == nil {
		served = &servedDocument{}
		s.docs[key] = served
		served.idle = time.AfterFunc(serverIdle, func() { s.forget(key, served) })
		if len(s.docs) > serverDocuments {
			s.dropOldest(served)
		}
	}
	served.used = time.Now()
	served.idle.Reset(serverIdle)
	s.mu.Unlock()
	served.open.Do(func() {
		// Later questions use the document too, so one shell that goes away
		// must not end its reads.
		src, err := NewRangeSource(context.Background(), read)
		if err == nil && src.Version() != key.version {
			err = ErrChanged
		}
		if err == nil {
			served.doc, err = OpenPreview(context.Background(), src, key.password)
		}
		served.err = err
	})
	if served.err != nil {
		s.forget(key, served)
	}
	return served.doc, served.err
}

func (s *Server) dropOldest(keep *servedDocument) {
	var oldest servedKey
	var found *servedDocument
	for key, served := range s.docs {
		if served != keep && (found == nil || served.used.Before(found.used)) {
			oldest, found = key, served
		}
	}
	if found != nil {
		delete(s.docs, oldest)
		go found.close()
	}
}

func (s *Server) forget(key servedKey, served *servedDocument) {
	s.mu.Lock()
	if s.docs[key] == served {
		delete(s.docs, key)
	}
	s.mu.Unlock()
	served.close()
}

// close waits for an open that runs. Questions that run finish.
func (d *servedDocument) close() {
	d.idle.Stop()
	d.open.Do(func() { d.err = ErrClosed })
	if d.doc != nil {
		d.doc.Close()
	}
}

// encodeSheet makes a page's picture small: most pages are black on white.
func encodeSheet(sheet *image.RGBA) ([]byte, error) {
	var picture image.Image = sheet
	gray := image.NewGray(sheet.Rect)
	for i := range gray.Pix {
		p := sheet.Pix[4*i : 4*i+3 : 4*i+3]
		if p[0] != p[1] || p[1] != p[2] {
			gray = nil
			break
		}
		gray.Pix[i] = p[0]
	}
	if gray != nil {
		picture = gray
	}
	var out bytes.Buffer
	if err := png.Encode(&out, picture); err != nil || out.Len() < photoBytes {
		return out.Bytes(), err
	}
	var photo bytes.Buffer
	if err := jpeg.Encode(&photo, picture, &jpeg.Options{Quality: 88}); err != nil || photo.Len() >= out.Len() {
		return out.Bytes(), nil
	}
	return photo.Bytes(), nil
}
