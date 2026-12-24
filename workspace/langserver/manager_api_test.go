package langserver

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"crude/types/insight"
)

func TestLSPManager_IsConfigured_FreshManager(t *testing.T) {
	m := New(testLogger{})
	t.Cleanup(m.Close)
	assert.False(t, m.IsConfigured(), "fresh manager with no clients and insight.LSPIdle should not be configured")
}

func TestLSPManager_AllDiagnostics_Empty(t *testing.T) {
	m := New(testLogger{})
	t.Cleanup(m.Close)
	all := m.AllDiagnostics()
	assert.Empty(t, all)
}

func TestLSPManager_AllDiagnostics_ReturnsCopy(t *testing.T) {
	m, client, snapshot := diagnosticFixture(t)
	client.Emit(client.Publication(snapshot.Path, []insight.LSPDiagnostic{
		{Line: 1, Col: 2, EndLine: 1, EndCol: 3, Severity: insight.DiagError, Message: "boom"},
	}))
	got := m.AllDiagnostics()
	require.Len(t, got, 1)

	// Mutating the returned map must not affect internal state.
	batch := got[snapshot.Path]
	require.Len(t, batch.Diagnostics, 1)
	require.NotEmpty(t, batch.Boundary.Context.UnknownInputs)
	require.NotNil(t, batch.ReportedVersion)
	batch.Diagnostics[0].Message = "injected"
	batch.Boundary.Context.UnknownInputs[0] = "injected"
	*batch.ReportedVersion = -1
	delete(got, snapshot.Path)
	actual := requireDiagnostic(t, m, snapshot.Path, "boom")
	require.NotEmpty(t, actual.Boundary.Context.UnknownInputs)
	assert.NotEqual(t, "injected", actual.Boundary.Context.UnknownInputs[0])
	require.NotNil(t, actual.ReportedVersion)
	assert.NotEqual(t, *batch.ReportedVersion, *actual.ReportedVersion)
}

func TestLSPManager_InvalidateDiagnosticsRetainsEvidence(t *testing.T) {
	m, client, snapshot := diagnosticFixture(t)
	client.Emit(client.Publication(snapshot.Path, []insight.LSPDiagnostic{{Severity: insight.DiagError, Message: "x"}}))
	before := requireDiagnostic(t, m, snapshot.Path, "x")
	servers := m.ServerHealthSnapshots()
	require.Len(t, servers, 1)
	require.True(t, m.StopServer(servers[0].ID))
	after, ok := m.FileDiagnostics(snapshot.Path)
	assert.True(t, ok)
	assert.Equal(t, before.ID, after.ID)
	assert.Equal(t, insight.Stale, after.State)
	assert.False(t, after.HasExactSource())
}

func TestLSPManager_Stop_ResetsState(t *testing.T) {
	m := New(testLogger{})
	t.Cleanup(m.Close)
	// Simulate a server having been started and connected.
	m.activeConnected = true
	m.activeStatus = insight.LSPConnected
	m.activeError = "fake"

	m.Stop()

	assert.False(t, m.activeConnected, "Stop should reset activeConnected")
	assert.Equal(t, insight.LSPIdle, m.activeStatus, "Stop should reset status to insight.LSPIdle")
	assert.Empty(t, m.activeError, "Stop should clear error")
	assert.Equal(t, 0, m.inflight, "Stop should reset in-flight count")
	assert.False(t, m.syncing, "Stop should clear syncing flag")
}
