package workstatus

import (
	"crypto/rand"
	"slices"

	"crude/types/statuscenter"
)

const (
	// noticeTail is how many changes an ordinary status update repeats, so that a
	// shell that missed some needs no request for them.
	noticeTail = 24
	// noticeRemovals is how many removed records the log remembers.
	noticeRemovals = 256
)

// noticeLog numbers the changes of the notification history. A shell that knows
// its place in them reads the rest, not the whole history again.
type noticeLog struct {
	id       string
	revision uint64
	changed  map[string]uint64 // the last change of each record in the history
	removed  []removedNotice   // oldest first
	floor    uint64            // removals up to here are forgotten
}

type removedNotice struct {
	id       string
	revision uint64
}

func newNoticeLog() noticeLog { return noticeLog{id: rand.Text(), changed: make(map[string]uint64)} }

func (l *noticeLog) change(id string) {
	if l.changed == nil {
		*l = newNoticeLog()
	}
	l.revision++
	l.changed[id] = l.revision
}

func (l *noticeLog) remove(id string) {
	l.revision++
	delete(l.changed, id)
	l.removed = append(l.removed, removedNotice{id, l.revision})
	if extra := len(l.removed) - noticeRemovals; extra > 0 {
		l.floor = l.removed[extra-1].revision
		l.removed = slices.Delete(l.removed, 0, extra)
	}
}

// NoticesSince returns what changed in the notification history after a cursor:
// all of it for a cursor of another history or one that is too old.
func (c *Center) NoticesSince(cursor statuscenter.NoticeCursor) statuscenter.NoticeChanges {
	if c == nil {
		return statuscenter.NoticeChanges{}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	from := cursor.Revision
	if cursor.Log != c.noticeLog.id || from > c.noticeLog.revision {
		from = 0
	}
	return c.noticesAfterLocked(from)
}

// LatestNotices returns the newest changes of the notification history.
func (c *Center) LatestNotices() statuscenter.NoticeChanges {
	if c == nil {
		return statuscenter.NoticeChanges{}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	log := &c.noticeLog
	revisions := make([]uint64, 0, len(log.changed)+len(log.removed))
	for _, revision := range log.changed {
		revisions = append(revisions, revision)
	}
	for _, record := range log.removed {
		revisions = append(revisions, record.revision)
	}
	if len(revisions) <= noticeTail {
		return c.noticesAfterLocked(0)
	}
	slices.Sort(revisions)
	return c.noticesAfterLocked(max(log.floor, revisions[len(revisions)-noticeTail]-1))
}

func (c *Center) noticesAfterLocked(from uint64) statuscenter.NoticeChanges {
	log := &c.noticeLog
	if from < log.floor {
		from = 0
	}
	out := statuscenter.NoticeChanges{From: from, Cursor: statuscenter.NoticeCursor{Log: log.id, Revision: log.revision}}
	for _, n := range slices.Backward(c.notifications) {
		if log.changed[n.ID] > from || from == 0 {
			out.Changed = append(out.Changed, n)
		}
	}
	if from == 0 {
		return out
	}
	for _, record := range log.removed {
		if record.revision > from {
			out.Removed = append(out.Removed, record.id)
		}
	}
	return out
}
