package capability

import (
	"strings"
	"testing"

	captypes "crude/types/capability"
)

func TestMentionRechecksRegistrationScopeAndPolicy(t *testing.T) {
	service, settings, source := capabilityFixture(t)
	ctx := t.Context()
	const skillID, serverID = "local:review", "review-server"
	settings.Skills[skillID] = captypes.SkillConfig{
		ID: skillID, Path: source, Mode: "manual", Scope: captypes.ScopeWorkspace,
	}
	settings.Connections[serverID] = captypes.ConnectionConfig{
		ID: serverID, Name: "review", Transport: "http", URL: "https://example.invalid/mcp", Scope: captypes.ScopeWorkspace,
	}
	if err := service.Configure(ctx, settings); err != nil {
		t.Fatal(err)
	}
	targets := make(map[string]captypes.MentionTarget)
	for _, entry := range service.Snapshot().Entries {
		targets[entry.ID] = entry.MentionTarget()
	}
	actor := captypes.RuntimeActor{ID: "root", Effects: []captypes.Effect{captypes.EffectRead}}
	if text, err := service.PrepareMention(ctx, actor, targets[skillID]); err != nil || !strings.Contains(text, `<skill source="local:review"`) {
		t.Fatalf("explicit manual skill preparation failed: %v", err)
	}
	if text, err := service.PrepareMention(ctx, actor, targets[serverID]); err != nil ||
		!strings.Contains(text, `id="review-server"`) || strings.Contains(text, "example.invalid") {
		t.Fatalf("server reference failed or includes private configuration: %q, %v", text, err)
	}
	if snapshot := service.Snapshot(); len(snapshot.Bindings) != 0 || len(snapshot.Connections) != 1 || snapshot.Connections[0].State != "not started" {
		t.Fatal("preparing one message changed a binding or started an MCP connection")
	}
	actor.SkillModes = map[string]string{skillID: "disabled"}
	if _, err := service.PrepareMention(ctx, actor, targets[skillID]); err == nil {
		t.Fatal("chip bypassed the agent skill policy")
	}
	actor.SkillModes = nil
	actor.SessionDisabled = []string{serverID}
	if _, err := service.PrepareMention(ctx, actor, targets[serverID]); err == nil {
		t.Fatal("chip bypassed the session's Off switch")
	}
	actor.SessionDisabled = nil
	other, err := New(t.TempDir(), t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := other.Configure(ctx, settings); err != nil {
		t.Fatal(err)
	}
	if _, err := other.PrepareMention(ctx, actor, targets[serverID]); err == nil {
		t.Fatal("a copied workspace registration resolved in another workspace")
	}
	replaced := settings.Connections[serverID]
	replaced.URL = "https://example.invalid/another-server"
	settings.Connections[serverID] = replaced
	delete(settings.Skills, skillID)
	if err := service.Configure(ctx, settings); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{skillID, serverID} {
		if _, err := service.PrepareMention(ctx, actor, targets[id]); err == nil {
			t.Fatalf("a stale chip silently resolved %s", id)
		}
	}
}
