package uv

import (
	"io"
	"testing"

	"github.com/muesli/cancelreader"
)

type viewSource struct {
	io.Reader
	views int
}

type sourceView struct{ io.Reader }

func (sourceView) Cancel() bool { return true }
func (sourceView) Close() error { return nil }

func (s *viewSource) CancelReader() (cancelreader.CancelReader, error) {
	s.views++
	return sourceView{s.Reader}, nil
}

func TestNewCancelReaderAsksSourceForView(t *testing.T) {
	source := &viewSource{}
	for range 2 {
		got, err := NewCancelReader(source)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := got.(sourceView); !ok {
			t.Fatalf("NewCancelReader returned %T, want the source's own view", got)
		}
	}
	if source.views != 2 {
		t.Fatalf("source made %d views, want one per reader", source.views)
	}
}
