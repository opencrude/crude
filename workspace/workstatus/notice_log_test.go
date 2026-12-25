package workstatus

import (
	"fmt"
	"testing"

	"crude/types/statuscenter"
)

func noticeIDs(records []statuscenter.NotificationRecord) []string {
	var out []string
	for _, n := range records {
		out = append(out, n.Summary)
	}
	return out
}

// A long history is not sent again for one new notice.
func TestLatestNoticesAreFewAndLeadToTheRest(t *testing.T) {
	c := New(nil, nil)
	defer c.Close()
	for i := range 300 {
		c.Notify(statuscenter.NotificationRecord{ID: fmt.Sprint("n", i), Summary: fmt.Sprint("notice ", i)})
	}
	latest := c.LatestNotices()
	if len(latest.Changed) != noticeTail || latest.From == 0 || latest.Changed[0].Summary != "notice 299" {
		t.Fatalf("latest: %d from %d", len(latest.Changed), latest.From)
	}
	seen := latest.Cursor
	c.MarkRead("n7", true)
	c.Notify(statuscenter.NotificationRecord{ID: "new", Summary: "new"})
	next := c.NoticesSince(seen)
	if got := noticeIDs(next.Changed); len(got) != 2 || got[0] != "new" || got[1] != "notice 7" || next.From != seen.Revision {
		t.Fatalf("changes: %v from %d", got, next.From)
	}
	if err := c.ClearSession(t.Context(), ""); err != nil { // removes every record without a session
		t.Fatal(err)
	}
	// More were removed than the log remembers: the shell reads all again.
	if gone := c.NoticesSince(next.Cursor); gone.From != 0 || len(gone.Changed) != 0 {
		t.Fatalf("after a clear: %d from %d", len(gone.Changed), gone.From)
	}
	if other := c.NoticesSince(statuscenter.NoticeCursor{Log: "another core", Revision: 1}); other.From != 0 {
		t.Fatal("a cursor of another history was used")
	}
}

func TestRemovedNoticesAreNamed(t *testing.T) {
	c := New(nil, nil)
	defer c.Close()
	c.Notify(statuscenter.NotificationRecord{ID: "keep", Summary: "keep"})
	c.Notify(statuscenter.NotificationRecord{ID: "drop", Summary: "drop", Owner: statuscenter.ResourceRef{SessionID: "s"}})
	seen := c.LatestNotices().Cursor
	if err := c.ClearSession(t.Context(), "s"); err != nil {
		t.Fatal(err)
	}
	if next := c.NoticesSince(seen); next.From == 0 || len(next.Changed) != 0 || len(next.Removed) != 1 || next.Removed[0] != "drop" {
		t.Fatalf("%+v", next)
	}
}
