package harness

import "testing"

// Crude can end while an agent starts. The server that starts in the
// background must not use what close already cleared.
func TestToolServerClosesWhileItStarts(t *testing.T) {
	for range 300 {
		s := &toolServer{}
		if _, err := s.open(toolPlace{}, nil, false); err != nil {
			t.Fatal(err)
		}
		s.close()
	}
}
