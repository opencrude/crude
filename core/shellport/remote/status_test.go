package remote

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"crude/types/statuscenter"
)

func denseNoticeReplica() (*statusReplica, time.Time) {
	now := time.Now()
	var notices []statuscenter.NotificationRecord
	for i := range 153 {
		notices = append(notices, statuscenter.NotificationRecord{ID: fmt.Sprint(i), UpdatedAt: now.Add(-time.Duration(i) * time.Second)})
	}
	s := newStatusReplica(nil)
	s.install(statusSnapshot{Version: 1, Notifications: notices})
	return s, now
}

func BenchmarkDenseNoticeFooterReads(b *testing.B) {
	s, now := denseNoticeReplica()
	b.ReportAllocs()
	for b.Loop() {
		_ = s.UnreadCount()
		_, _ = s.LatestTransient(now, 5*time.Second)
	}
}

func TestDenseNoticeFooterReads(t *testing.T) {
	s, now := denseNoticeReplica()
	if n := testing.AllocsPerRun(10, func() {
		if s.UnreadCount() != 153 {
			t.Fatal("wrong unread count")
		}
		if _, ok := s.LatestTransient(now, time.Second); ok {
			t.Fatal("history shown as a toast")
		}
	}); n != 0 {
		t.Fatalf("reading a footer badge and toast allocated %v times per frame", n)
	}
	s.transient = []statuscenter.NotificationRecord{{ID: "local", Transient: true, UpdatedAt: now}}
	s.install(statusSnapshot{Version: 2, Notifications: []statuscenter.NotificationRecord{
		{ID: "dismissed", Dismissed: true}, {ID: "read", Read: true}, {ID: "unread"},
		{ID: "command:" + strings.Repeat("a", 64) + ":failed", DedupKey: "command:" + strings.Repeat("a", 64) + ":failed",
			Source: "background-command", Owner: statuscenter.ResourceRef{Kind: statuscenter.ResourceAgent},
			Summary: "Background job failed", Detail: "Open the agent transcript for details."},
		{ID: "core", Transient: true, UpdatedAt: now.Add(time.Second)},
	}})
	if toast, ok := s.LatestTransient(now.Add(time.Second), time.Second); !ok || toast.ID != "core" || s.UnreadCount() != 1 {
		t.Fatalf("wrong newest toast or unread count: %+v", toast)
	}
	if _, ok := s.LatestTransient(now.Add(time.Minute), time.Second); ok {
		t.Fatal("expired toast stayed visible")
	}
	if len(s.Notifications(false)) != 4 || len(s.Notifications(true)) != 6 {
		t.Fatal("shell must retain the old alert as evidence without showing it in Notices")
	}
}

func BenchmarkAgentTabStatus(b *testing.B) {
	s := newStatusReplica(nil)
	snapshot := statusSnapshot{Version: 1}
	for i := range 512 {
		snapshot.Agents = append(snapshot.Agents, statuscenter.AgentStatusSnapshot{Ref: statuscenter.ResourceRef{ID: fmt.Sprint(i)}})
	}
	s.install(snapshot)
	for b.Loop() {
		for i := range 32 {
			if _, ok := s.Agent(snapshot.Agents[511-i].Ref.ID); !ok {
				b.Fatal("missing agent")
			}
		}
	}
}

func TestStatusReplicaRejectsOlderSnapshotWithoutLosingNotices(t *testing.T) {
	s := newStatusReplica(nil)
	s.install(statusSnapshot{Version: 4, Notifications: []statuscenter.NotificationRecord{{ID: "current", Summary: "Current evidence"}}})
	if s.install(statusSnapshot{Version: 3}) || len(s.Notifications(false)) != 1 {
		t.Fatal("older status snapshot erased current Notices")
	}
	s.resetRevision()
	if !s.install(statusSnapshot{Version: 1, Notifications: []statuscenter.NotificationRecord{{ID: "recovered", Summary: "Cold recovered notice"}}}) || s.Notifications(false)[0].ID != "recovered" {
		t.Fatal("reconnected core could not publish its new version domain")
	}
}

type replicaLog struct{ lines []string }

func (l *replicaLog) Debug(string, string, ...any) {}
func (l *replicaLog) Info(string, string, ...any)  {}
func (l *replicaLog) Warn(tag, msg string, pairs ...any) {
	l.lines = append(l.lines, "WARN "+tag+" "+msg+" "+fmt.Sprint(pairs...))
}
func (l *replicaLog) Error(tag, msg string, pairs ...any) {
	l.lines = append(l.lines, "ERROR "+tag+" "+msg+" "+fmt.Sprint(pairs...))
}

// A short notice exists only in the shell that shows it, so the shell's own
// log records a warning or an error among them; the core never sees it.
func TestShortNoticeWarningsGoToTheShellLog(t *testing.T) {
	log := &replicaLog{}
	s := newStatusReplica(&Workspace{logger: log})
	s.Notify(statuscenter.NotificationRecord{Severity: statuscenter.SeverityInfo, Summary: "Copied", Transient: true})
	s.Notify(statuscenter.NotificationRecord{Severity: statuscenter.SeverityWarning, Source: "agent", Summary: "Agent stopped", Transient: true})
	if len(log.lines) != 1 || !strings.Contains(log.lines[0], "WARN NOTICE shown") || !strings.Contains(log.lines[0], "Agent stopped") {
		t.Fatalf("shell log lines: %q", log.lines)
	}
	newStatusReplica(nil).Notify(statuscenter.NotificationRecord{Severity: statuscenter.SeverityError, Summary: "no shell", Transient: true})
}
