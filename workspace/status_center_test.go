package workspace

import (
	"slices"
	"strings"
	"testing"

	"crude/workspace/workstatus"

	"crude/types/statuscenter"
)

func TestStatusCenterDeduplicatesAndPersistsNotificationState(t *testing.T) {
	wdb := openTestWorkspaceDB(t)
	center := workstatus.New(wdb.DB, nopLogger{})
	id := center.Notify(statuscenter.NotificationRecord{
		DedupKey: "lsp:gopls", Owner: statuscenter.ResourceRef{Kind: statuscenter.ResourceLSP, ID: "gopls"},
		Severity: statuscenter.SeverityError, Source: "lsp", Summary: "gopls failed", Detail: "first",
	})
	if got := center.Notify(statuscenter.NotificationRecord{
		DedupKey: "lsp:gopls", Owner: statuscenter.ResourceRef{Kind: statuscenter.ResourceLSP, ID: "gopls"},
		Severity: statuscenter.SeverityError, Source: "lsp", Summary: "gopls failed", Detail: "second",
	}); got != id {
		t.Fatalf("deduplicated ID changed: %q != %q", got, id)
	}
	if !center.MarkRead(id, true) || !center.ResolveNotification(id) {
		t.Fatal("could not update notification lifecycle")
	}
	center.Close()

	reopened := workstatus.New(wdb.DB, nopLogger{})
	defer reopened.Close()
	if err := reopened.Hydrate(); err != nil {
		t.Fatal(err)
	}
	notices := reopened.Notifications(false)
	if len(notices) != 1 || notices[0].ID != id || notices[0].Occurrences != 2 || notices[0].Detail != "second" || !notices[0].Read || notices[0].ResolvedAt.IsZero() {
		t.Fatalf("notification did not round-trip: %+v", notices)
	}
}

func TestHistoricalJobAlertsStayInEvidenceNotNotices(t *testing.T) {
	db := openTestWorkspaceDB(t)
	c := workstatus.New(db.DB, nil)
	t.Cleanup(c.Close)
	old := statuscenter.NotificationRecord{
		ID: "command:" + strings.Repeat("a", 64) + ":failed", Source: "background-command",
		Summary: "Background job failed", Detail: "Open the agent transcript for details.",
		Owner:    statuscenter.ResourceRef{Kind: statuscenter.ResourceAgent, ID: "agent", SessionID: "session"},
		Severity: statuscenter.SeverityError,
	}
	old.DedupKey = old.ID
	c.Notify(old)
	c.Notify(statuscenter.NotificationRecord{
		ID: "modern", Source: old.Source, Summary: "Background job failed: scan",
		Severity: statuscenter.SeverityError, Detail: "Could not verify process shutdown.",
	})
	c.Close()

	c = workstatus.New(db.DB, nil)
	t.Cleanup(c.Close)
	if err := c.Hydrate(); err != nil {
		t.Fatal(err)
	}
	active := c.Notifications(false)
	if len(active) != 1 || active[0].ID != "modern" || c.UnreadCount() != 1 {
		t.Fatalf("active list or badge includes retired generic job alerts: %+v", active)
	}
	before := active[0].UpdatedAt
	if !c.MarkRead("modern", true) || !c.Notifications(false)[0].UpdatedAt.Equal(before) {
		t.Fatal("reading a notice reset the time of its last occurrence")
	}
	if all := c.Notifications(true); len(all) != 2 || !slices.ContainsFunc(all, func(n statuscenter.NotificationRecord) bool {
		return n.ID == old.ID && !n.Read && !n.Dismissed
	}) {
		t.Fatalf("original records or read choices did not survive: %+v", all)
	}
}

func TestStatusCenterHydrateBroadcastsOnlyNewContent(t *testing.T) {
	wdb := openTestWorkspaceDB(t)
	writer := workstatus.New(wdb.DB, nil)
	writer.Notify(statuscenter.NotificationRecord{Summary: "saved externally"})
	writer.Close()
	c := workstatus.New(wdb.DB, nil)
	defer c.Close()
	_, wake := c.Changed()
	if err := c.Hydrate(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-wake:
	default:
		t.Fatal("hydration did not wake status owner")
	}
	if got := c.Notifications(false); len(got) != 1 || got[0].Summary != "saved externally" {
		t.Fatal(got)
	}
	version, wake := c.Changed()
	if err := c.Hydrate(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-wake:
		t.Fatal("duplicate hydration broadcast")
	default:
	}
	if c.Version() != version {
		t.Fatal("duplicate hydration advanced version")
	}
}
