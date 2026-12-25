package pdfdoc

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"io"
	"math"
	"sync/atomic"
)

// A shell in a browser has no PDF engine. It opens a RemoteSource, whose
// questions the engine of the core's computer answers (Server). So a page
// arrives as a picture of the part that shows, and the file stays where it is.

// Question asks for one part of a document.
type Question struct {
	Part     string  // version, open, outline, measure, label, render, images, text or plain
	Version  string  `json:",omitempty"` // the file that open saw
	Password string  `json:",omitempty"`
	Page     int     `json:",omitempty"`
	End      int     `json:",omitempty"`
	Scale    float64 `json:",omitempty"`
	Clip     image.Rectangle
	Label    string `json:",omitempty"`
}

// Answer is what the engine found. A picture travels beside it.
type Answer struct {
	Error   string `json:",omitempty"`
	Version string `json:",omitempty"`
	Info    *Info  `json:",omitempty"`
	Pages   []Page `json:",omitempty"`
	Outline []OutlineItem
	Page    int     `json:",omitempty"`
	Images  []Box   `json:",omitempty"`
	Text    string  `json:",omitempty"`
	Boxes   []int32 `json:",omitempty"` // four for each rune, in 1/100 point
	Links   []Link  `json:",omitempty"`
}

// remoteErrors are the errors that keep their meaning on the way.
var remoteErrors = map[string]error{
	"password": ErrPassword, "damaged": ErrDamaged, "changed": ErrChanged, "engine": ErrEngine,
}

func errorName(err error) string {
	for name, known := range remoteErrors {
		if errors.Is(err, known) {
			return name
		}
	}
	return err.Error()
}

// RemoteSource is a PDF file that another computer reads and draws.
type RemoteSource struct {
	ask     func(ctx context.Context, question []byte) (answer, picture []byte, err error)
	version atomic.Pointer[string]
}

// NewRemoteSource returns a file whose engine is behind ask.
func NewRemoteSource(ask func(ctx context.Context, question []byte) (answer, picture []byte, err error)) *RemoteSource {
	return &RemoteSource{ask: ask}
}

// ReadAt has no bytes: they stay on the other computer.
func (*RemoteSource) ReadAt([]byte, int64) (int, error) { return 0, io.ErrUnexpectedEOF }

// Size is not known here.
func (*RemoteSource) Size() int64 { return 0 }

// Version returns the version of the file that the engine saw last, or "" before
// the first answer about it.
func (s *RemoteSource) Version() string {
	if version := s.version.Load(); version != nil {
		return *version
	}
	return ""
}

// ReadVersion asks for the version that the file has now.
func (s *RemoteSource) ReadVersion(ctx context.Context) (string, error) {
	answer, _, err := s.Ask(ctx, Question{Part: "version"})
	return answer.Version, err
}

// Ask sends a question to the engine.
func (s *RemoteSource) Ask(ctx context.Context, question Question) (Answer, []byte, error) {
	body, err := json.Marshal(question)
	if err != nil {
		return Answer{}, nil, err
	}
	reply, picture, err := s.ask(ctx, body)
	if err != nil {
		return Answer{}, nil, err
	}
	var answer Answer
	if err := json.Unmarshal(reply, &answer); err != nil {
		return Answer{}, nil, err
	}
	if answer.Error != "" {
		if known := remoteErrors[answer.Error]; known != nil {
			return Answer{}, nil, known
		}
		return Answer{}, nil, errors.New(answer.Error)
	}
	if answer.Version != "" {
		s.version.Store(&answer.Version)
	}
	return answer, picture, nil
}

const boxUnit = 100

func packBoxes(boxes []Box) []int32 {
	out := make([]int32, 0, 4*len(boxes))
	for _, b := range boxes {
		for _, v := range [4]float64{b.X0, b.Y0, b.X1, b.Y1} {
			out = append(out, int32(math.Round(max(-1e7, min(1e7, v))*boxUnit)))
		}
	}
	return out
}

func unpackBoxes(packed []int32) []Box {
	out := make([]Box, len(packed)/4)
	for i := range out {
		p := packed[4*i:]
		out[i] = Box{float64(p[0]) / boxUnit, float64(p[1]) / boxUnit, float64(p[2]) / boxUnit, float64(p[3]) / boxUnit}
	}
	return out
}

// PageText puts a page's text together again.
func (a *Answer) PageText() (*PageText, error) {
	text := &PageText{Text: []rune(a.Text), Boxes: unpackBoxes(a.Boxes), Links: a.Links}
	if len(text.Text) != len(text.Boxes) {
		return nil, ErrDamaged
	}
	return text, nil
}
