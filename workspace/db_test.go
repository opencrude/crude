package workspace

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"crude/agent/collaboration"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/types/statuscenter"
	"crude/workspace/agentstate"
)

// openTestWorkspaceDB creates a workspace DB in a temp dir and returns it.
// The caller does not need to close it; t.Cleanup handles that.
func openTestWorkspaceDB(t *testing.T) *DB {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "workspace.db")
	wdb, err := openWorkspaceDBAt(dbPath)
	if err != nil {
		t.Fatalf("openWorkspaceDBAt: %v", err)
	}
	t.Cleanup(func() { _ = wdb.Close() })
	return wdb
}

func TestCollaborationReadDoesNotWaitForWorkspaceWriter(t *testing.T) {
	db := openTestWorkspaceDB(t)
	store, err := db.AttachCollaboration("workspace", filepath.Join(db.Dir, "locks"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	agent, err := store.RegisterAgent(t.Context(), collaboration.AgentRegistration{
		ID: "agent", Name: "Agent", SessionID: "session", Category: "crafter", OwnerInstance: "instance",
	})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.DB.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE collaboration_state SET last_sequence=last_sequence WHERE singleton=1`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	got, err := store.Agent(ctx, agent.ID)
	if err != nil || got.RuntimeEpoch != agent.RuntimeEpoch {
		t.Fatalf("read waited for the writer or lost the committed owner: epoch=%d err=%v", got.RuntimeEpoch, err)
	}
}

// openTestSessionDB creates a session DB in a temp dir, seeds a single
// session row, and returns the open handle plus the session ID.
func openTestSessionDB(t *testing.T, sessionID string) *sql.DB {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, sessionID+".db")
	db, err := sessiondb.OpenAndMigrate(dbPath)
	if err != nil {
		t.Fatalf("OpenAndMigrate session db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := sessiondb.Create(db, sessiondb.SessionMeta{
		ID:          sessionID,
		ProjectPath: "/tmp/project",
		ProjectName: "project",
		Model:       "test-model",
		Provider:    "test",
		CreatedAt:   1000,
	}); err != nil {
		t.Fatalf("sessiondb.Create: %v", err)
	}
	return db
}

// registryCost reads total_cost back from workspace_sessions for assertions.
func registryCost(t *testing.T, wdb *DB, sessionID string) float64 {
	t.Helper()
	var got float64
	err := wdb.DB.QueryRow(
		`SELECT total_cost FROM workspace_sessions WHERE session_id = ?`, sessionID,
	).Scan(&got)
	if err != nil {
		t.Fatalf("registry cost read: %v", err)
	}
	return got
}

// registryRow returns the full workspace_sessions row for assertions.
func registryRow(t *testing.T, wdb *DB, sessionID string) (
	turnCount, messageCount int, firstPrompt, lastPrompt string, totalCost float64,
) {
	t.Helper()
	var fp, lp sql.NullString
	err := wdb.DB.QueryRow(`
		SELECT turn_count, message_count, first_prompt, last_prompt, total_cost
		FROM workspace_sessions WHERE session_id = ?
	`, sessionID).Scan(&turnCount, &messageCount, &fp, &lp, &totalCost)
	if err != nil {
		t.Fatalf("registry row read: %v", err)
	}
	if fp.Valid {
		firstPrompt = fp.String
	}
	if lp.Valid {
		lastPrompt = lp.String
	}
	return
}

func TestUpdateSessionCost(t *testing.T) {
	wdb := openTestWorkspaceDB(t)
	const sid = "sess-cost-1"
	if err := wdb.RegisterSession(sid, "/tmp/project", "project", "m", "p"); err != nil {
		t.Fatalf("RegisterSession: %v", err)
	}

	// Initial cost is 0.0.
	if got := registryCost(t, wdb, sid); got != 0.0 {
		t.Fatalf("initial cost: expected 0.0, got %v", got)
	}

	// Push a live cost update.
	if err := wdb.UpdateSessionCost(sid, 0.42); err != nil {
		t.Fatalf("UpdateSessionCost: %v", err)
	}
	if got := registryCost(t, wdb, sid); got != 0.42 {
		t.Fatalf("after first push: expected 0.42, got %v", got)
	}

	// Push again: cumulative cost replaces (not adds). The workspace tracks
	// the running total in memory and pushes the snapshot.
	if err := wdb.UpdateSessionCost(sid, 0.71); err != nil {
		t.Fatalf("UpdateSessionCost #2: %v", err)
	}
	if got := registryCost(t, wdb, sid); got != 0.71 {
		t.Fatalf("after second push: expected 0.71, got %v", got)
	}
}

func TestSavedWorkspaceErrandIsNotAnOrdinarySession(t *testing.T) {
	db := openTestWorkspaceDB(t)
	for _, id := range []string{"workspace-errand", "ordinary"} {
		if err := db.RegisterSession(id, "/project", "Project", "model", "provider"); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SetSetting(workspaceErrandSessionKey, "workspace-errand"); err != nil {
		t.Fatal(err)
	}
	sessions, err := db.ListSessions()
	if err != nil || len(sessions) != 1 || sessions[0].ID != "ordinary" {
		t.Fatalf("saved workspace Errand leaked into session browsing: %+v %v", sessions, err)
	}
	var count int
	if err := db.DB.QueryRow("SELECT count(*) FROM workspace_sessions").Scan(&count); err != nil || count != 2 {
		t.Fatal("filter deleted the workspace agent or its registry record", count, err)
	}
}

func TestWorkspaceSessionsOrderByUse(t *testing.T) {
	ctx := t.Context()
	db := openTestWorkspaceDB(t)
	for id, created := range map[string]int64{"older": 10, "newer": 20} {
		if err := db.RegisterSession(id, db.Dir, "Project", "model", "provider"); err != nil {
			t.Fatal(err)
		}
		if _, err := db.DB.Exec(`UPDATE workspace_sessions SET created_at=? WHERE session_id=?`, created, id); err != nil {
			t.Fatal(err)
		}
	}
	expectFirst := func(id string, at int64) {
		t.Helper()
		got, err := db.ListSessions()
		if err != nil || len(got) != 2 || got[0].ID != id || got[0].LastUsedAt != at {
			t.Fatalf("want %s at %d first, got %+v: %v", id, at, got, err)
		}
	}
	expectFirst("newer", 20)
	store, err := db.AttachCollaboration("workspace", filepath.Join(db.Dir, "locks"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	agent, err := store.RegisterAgent(ctx, collaboration.AgentRegistration{
		ID: "agent", Name: "Older agent", SessionID: "older", OwnerInstance: "core",
	})
	if err != nil {
		t.Fatal(err)
	}
	run, err := store.StartRun(ctx, collaboration.StartRunRequest{
		AgentID: agent.ID, RuntimeEpoch: agent.RuntimeEpoch, Origin: collaboration.OriginRuntime,
	})
	if err != nil {
		t.Fatal(err)
	}
	expectFirst("newer", 20) // a background turn is not a use
	event, err := store.Publish(ctx, collaboration.PublishRequest{
		SenderID: "human", IdempotencyKey: "steer-older", RecipientIDs: []string{agent.ID},
		Origin: collaboration.OriginHuman, Kind: collaboration.EventHumanSteering, RunID: run.ID, Body: "Change direction",
	})
	if err != nil {
		t.Fatal(err)
	}
	pending, err := store.ReservePending(ctx, collaboration.ReserveRequest{
		RecipientID: agent.ID, RuntimeEpoch: agent.RuntimeEpoch,
	})
	if err != nil || len(pending) != 1 || pending[0].Event.ID != event.Event.ID {
		t.Fatalf("reserve steering: %+v %v", pending, err)
	}
	delivery, err := store.Admit(ctx, collaboration.AdmitRequest{
		DeliveryID: pending[0].Delivery.ID, RecipientID: agent.ID, RuntimeEpoch: agent.RuntimeEpoch,
		ExpectedVersion: pending[0].Delivery.Version, ContextCommitID: "steer-commit",
	})
	if err != nil {
		t.Fatal(err)
	}
	expectFirst("older", delivery.CreatedAt.UnixNano())
	if err := db.CloseSession("older"); err != nil {
		t.Fatal(err)
	}
	expectFirst("older", delivery.CreatedAt.UnixNano()) // shutdown is not a use
	opened := delivery.CreatedAt.Add(time.Second)
	if err := db.recordSessionOpen(ctx, "newer", opened); err != nil {
		t.Fatal(err)
	}
	if err := db.recordSessionOpen(ctx, "newer", time.Unix(0, 15)); err != nil {
		t.Fatal(err)
	}
	expectFirst("newer", opened.UnixNano())
	if err := db.ForgetSession("newer"); err != nil || db.Setting(sessionOpenedPrefix+"newer") != "" {
		t.Fatalf("forget left the session's open record: %v", err)
	}
}

func TestUpdateSessionCostUnknownSessionNoOp(t *testing.T) {
	wdb := openTestWorkspaceDB(t)
	// Updating a session that was never registered should not error;
	// the UPDATE just matches zero rows.
	if err := wdb.UpdateSessionCost("never-registered", 1.0); err != nil {
		t.Fatalf("UpdateSessionCost on unknown session: %v", err)
	}
}

func TestSyncSessionMetaFromDBPullsAllFields(t *testing.T) {
	wdb := openTestWorkspaceDB(t)
	const sid = "sess-sync-1"
	if err := wdb.RegisterSession(sid, "/tmp/project", "project", "m", "p"); err != nil {
		t.Fatalf("RegisterSession: %v", err)
	}

	// Build a session DB with realistic messages and request-level accounting.
	sdb := openTestSessionDB(t, sid)
	if err := sessiondb.UpdateFirstPrompt(sdb, sid, "first prompt text"); err != nil {
		t.Fatalf("UpdateFirstPrompt: %v", err)
	}
	if err := sessiondb.UpdateLastPrompt(sdb, sid, "last prompt text"); err != nil {
		t.Fatalf("UpdateLastPrompt: %v", err)
	}
	// ReplaceMessages updates message_count and turn_count on the sessions row.
	if _, err := sessiondb.ReplaceMessages(sdb, sid, []provider.ChatMessage{
		{Role: "user", Content: provider.TextContent("hello")},
		{Role: "user", Content: provider.TextContent("hi again")},
	}, []int{1, 2}); err != nil {
		t.Fatalf("ReplaceMessages: %v", err)
	}
	for _, record := range []sessiondb.UsageRecord{
		{RequestID: "req-1", SessionID: sid, AgentID: "root", CostUSD: 0.05, CostKnown: true, CreatedAt: 1, UpdatedAt: 1},
		{RequestID: "req-2", SessionID: sid, AgentID: "root", CostUSD: 0.073, CostKnown: true, CreatedAt: 2, UpdatedAt: 2},
	} {
		if err := sessiondb.UpsertUsageRecord(sdb, record); err != nil {
			t.Fatal(err)
		}
	}

	if err := wdb.syncSessionMetaFromDB(sdb, sid); err != nil {
		t.Fatalf("syncSessionMetaFromDB: %v", err)
	}

	turnCount, messageCount, firstPrompt, lastPrompt, totalCost :=
		registryRow(t, wdb, sid)
	if turnCount != 2 {
		t.Errorf("turn_count: expected 2, got %d", turnCount)
	}
	if messageCount != 2 {
		t.Errorf("message_count: expected 2, got %d", messageCount)
	}
	if firstPrompt != "first prompt text" {
		t.Errorf("first_prompt: expected %q, got %q", "first prompt text", firstPrompt)
	}
	if lastPrompt != "last prompt text" {
		t.Errorf("last_prompt: expected %q, got %q", "last prompt text", lastPrompt)
	}
	if totalCost != 0.123 {
		t.Errorf("total_cost: expected 0.123 (latest snapshot), got %v", totalCost)
	}
}

func TestSyncSessionMetaFromDBNoCostSnapshots(t *testing.T) {
	wdb := openTestWorkspaceDB(t)
	const sid = "sess-sync-2"
	if err := wdb.RegisterSession(sid, "/tmp/project", "project", "m", "p"); err != nil {
		t.Fatalf("RegisterSession: %v", err)
	}
	sdb := openTestSessionDB(t, sid)

	if err := wdb.syncSessionMetaFromDB(sdb, sid); err != nil {
		t.Fatalf("syncSessionMetaFromDB: %v", err)
	}
	// No cost snapshots → cost should be 0.0, not an error.
	if got := registryCost(t, wdb, sid); got != 0.0 {
		t.Errorf("total_cost with no snapshots: expected 0.0, got %v", got)
	}
}

// TestRecordAgentUsagePushesCostToRegistry verifies the push path: after
// RecordAgentUsage updates the in-memory session cost, the cumulative cost
// is written to the workspace_sessions registry without re-opening the
// per-session DB.
func TestRecordAgentUsagePushesCostToRegistry(t *testing.T) {
	wdb := openTestWorkspaceDB(t)
	const sid = "sess-usage-1"
	if err := wdb.RegisterSession(sid, "/tmp/project", "project", "m", "p"); err != nil {
		t.Fatalf("RegisterSession: %v", err)
	}

	mgr := agentstate.NewManager()
	mgr.AddOrchestrator("orch", &agentstate.State{})
	sess := &Session{SessionID: sid, AgentID: "orch"}
	ws := &Workspace{
		AgentMgr:        mgr,
		WorkspaceDB:     wdb,
		SessionsByAgent: map[string]*Session{"orch": sess},
		Logger:          nopLogger{},
	}
	ws.registryCostWriter = newRegistryCostWriter(wdb, ws.Logger)
	defer ws.registryCostWriter.Close()

	// First usage event: cost 0.25.
	if _, ok := ws.RecordAgentUsage("orch", map[string]any{
		"request_id": "request-one", "cost_known": true,
		"prompt":     float64(10),
		"completion": float64(4),
		"cost":       0.25,
	}); !ok {
		t.Fatal("RecordAgentUsage #1 rejected valid event")
	}
	if got := waitRegistryCost(t, wdb, sid, 0.25); got != 0.25 {
		t.Fatalf("after first usage: registry cost expected 0.25, got %v", got)
	}

	// Second usage event: cost 0.30 → cumulative 0.55.
	if _, ok := ws.RecordAgentUsage("orch", map[string]any{
		"request_id": "request-two", "cost_known": true,
		"prompt":     float64(20),
		"completion": float64(8),
		"cost":       0.30,
	}); !ok {
		t.Fatal("RecordAgentUsage #2 rejected valid event")
	}
	if got := waitRegistryCost(t, wdb, sid, 0.55); got != 0.55 {
		t.Fatalf("after second usage: registry cost expected 0.55 (cumulative), got %v", got)
	}
	if summary, ok := ws.UsageSummary("orch", statuscenter.UsageSession); !ok || summary.Cost.USD != 0.55 {
		t.Fatalf("request-ledger session cost: %#v ok=%v", summary, ok)
	}
}

func waitRegistryCost(t *testing.T, db *DB, sessionID string, want float64) float64 {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		got := registryCost(t, db, sessionID)
		if got == want || time.Now().After(deadline) {
			return got
		}
		time.Sleep(time.Millisecond)
	}
}

// TestRecordAgentUsageWithoutWorkspaceDBDoesNotPanic verifies the push path
// is a no-op when the workspace has no DB (e.g., in unit tests, or if the DB
// failed to open). Must not panic and must still return the usage snapshot.
func TestRecordAgentUsageWithoutWorkspaceDBDoesNotPanic(t *testing.T) {
	mgr := agentstate.NewManager()
	mgr.AddOrchestrator("orch", &agentstate.State{})
	sess := &Session{SessionID: "sess-x", AgentID: "orch"}
	ws := &Workspace{
		AgentMgr:        mgr,
		WorkspaceDB:     nil, // no DB
		SessionsByAgent: map[string]*Session{"orch": sess},
		Logger:          nopLogger{},
	}
	got, ok := ws.RecordAgentUsage("orch", map[string]any{
		"request_id": "request", "cost_known": true,
		"prompt":     float64(1),
		"completion": float64(1),
		"cost":       0.01,
	})
	if !ok {
		t.Fatal("RecordAgentUsage rejected valid event without DB")
	}
	if got.Cost.USD != 0.01 {
		t.Fatalf("usage summary cost: expected 0.01, got %v", got.Cost.USD)
	}
}

// nopLogger is a Logger that discards everything. Used in tests where the
// workspace code may emit warnings (e.g., sync failures) but the test does
// not care about log output.
type nopLogger struct{}

func (nopLogger) Debug(tag, msg string, pairs ...any) {}
func (nopLogger) Info(tag, msg string, pairs ...any)  {}
func (nopLogger) Warn(tag, msg string, pairs ...any)  {}
func (nopLogger) Error(tag, msg string, pairs ...any) {}
