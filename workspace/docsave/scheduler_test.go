package docsave

import (
	"testing"
	"time"
)

func TestDocumentDeadlinesRejectReplacementCancellationAndClose(t *testing.T) {
	s := NewScheduler(nil)
	t.Cleanup(s.Close)
	s.Schedule("buffer", "old-path", 1, time.Hour)
	first := s.deadlines["buffer"].due
	s.Schedule("buffer", "new-path", 2, time.Hour)
	second := s.deadlines["buffer"].due
	if s.AcceptDue(first) {
		t.Fatal("accepted replaced deadline")
	}
	wrong := second
	wrong.Revision++
	if s.AcceptDue(wrong) {
		t.Fatal("accepted mismatched deadline")
	}
	if !s.AcceptDue(second) || s.AcceptDue(second) {
		t.Fatal("current deadline was not consumed exactly once")
	}
	s.Schedule("buffer", "new-path", 3, time.Hour)
	cancelled := s.deadlines["buffer"].due
	s.Cancel("buffer")
	if s.AcceptDue(cancelled) {
		t.Fatal("accepted cancelled deadline")
	}
	s.Schedule("buffer", "new-path", 4, time.Hour)
	closed := s.deadlines["buffer"].due
	s.Close()
	s.Schedule("buffer", "new-path", 5, time.Hour)
	if s.AcceptDue(closed) || len(s.deadlines) != 0 {
		t.Fatal("closed service retained deadline")
	}
}
