package tea

import (
	"bytes"
	"strings"
	"testing"
)

func TestFileDropRegistrationFollowsTerminalLifetime(t *testing.T) {
	var out bytes.Buffer
	r := newCursedRenderer(&out, nil, 12, 3)
	v := NewView("files")
	v.AltScreen, v.FileDrops, v.RemoteFileDrops = true, true, true
	show := func() string {
		out.Reset()
		r.render(v)
		if err := r.flush(false); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := show(); !strings.Contains(got, "\x1b]72;t=a;text/uri-list\x1b\\") || !strings.Contains(got, "\x1b]72;t=a:x=1;") {
		t.Fatalf("no remote offer registration: %q", got)
	}
	if got := show(); strings.Contains(got, "\x1b]72;") {
		t.Fatal("idle render reset the current offer")
	}
	v.FileDrops = false
	if got := show(); !strings.Contains(got, "\x1b]72;t=A\x1b\\") {
		t.Fatal("registration survived opt-out")
	}
	v.FileDrops, v.RemoteFileDrops = true, false
	if got := show(); !strings.Contains(got, "t=a;text/uri-list") || strings.Contains(got, "t=a:x=1") || !strings.Contains(got, "t=o:x=1") {
		t.Fatal("local registration requested remote transfer")
	}
	out.Reset()
	if err := r.close(); err != nil || !strings.Contains(out.String(), "\x1b]72;t=A\x1b\\") || !strings.Contains(out.String(), "t=o:x=2") {
		t.Fatal("registration outlived renderer", err)
	}
}
