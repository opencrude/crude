package prompt

import (
	"crude/types/command"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEngineeringContractInEveryExecutionMode(t *testing.T) {
	prompts := map[string]string{
		"solo":         BuildRoot(RootOptions{WorkDir: t.TempDir()}),
		"orchestrator": BuildRoot(RootOptions{MultiAgent: true, WorkDir: t.TempDir()}),
	}
	for _, category := range []string{"researcher", "crafter", "errand"} {
		child, _ := BuildChild(ChildOptions{Category: category, WorkDir: t.TempDir()})
		prompts[category] = child
	}
	for name, text := range prompts {
		t.Run(name, func(t *testing.T) {
			if strings.Count(text, EngineeringContract) != 1 {
				t.Fatal("prompt must include exactly one canonical engineering contract")
			}
			if strings.Count(text, RuntimeCapabilities) != 1 {
				t.Fatal("prompt must include exactly one runtime capability contract")
			}
			if strings.Count(text, CollaborationWorkflow) != 1 {
				t.Fatal("prompt must include exactly one collaboration workflow")
			}
			if !strings.Contains(text, "never call an edit tool with identical old and new content") ||
				strings.Contains(text, "Prefer incremental edits over whole-file rewrites") {
				t.Fatal("all agents must skip no-op edits without forcing incremental patches")
			}
			var document struct {
				Engineering struct {
					Rules []string `xml:"rule"`
				} `xml:"engineering_contract"`
			}
			if err := xml.Unmarshal([]byte(text), &document); err != nil {
				t.Fatalf("prompt is not valid XML: %v", err)
			}
			rules := strings.Join(document.Engineering.Rules, "\n")
			for _, required := range []string{"user-visible outcome and acceptance criteria", "authoritative data and state", "not merely the smallest local patch", "reuse a component only when its semantics fit", "independently of the proposed implementation", "what must stay absent", "When corrected or interrupted", "not the investigation superficial", "Batch related reads and coherent edits", "Stay within the requested or delegated scope", "state any unverified behavior"} {
				if !strings.Contains(rules, required) {
					t.Errorf("engineering contract missing %q", required)
				}
			}
			for _, required := range []string{"workspace IDE runtime", "Skills and MCP", "delivered automatically", "active attached run", "Never use it for routine progress", "immutable reports"} {
				if !strings.Contains(text, required) {
					t.Errorf("runtime capability contract missing %q", required)
				}
			}
		})
	}
	for _, mode := range []string{"solo", "orchestrator"} {
		for _, want := range []string{"<activity_communication>", "brief, truthful progress update", "in the same response as the tool calls", "automatically groups routine settled tool calls", "A response without tool calls ends your turn", "Never send progress text alone"} {
			if !strings.Contains(prompts[mode], want) {
				t.Errorf("%s prompt missing activity guidance %q", mode, want)
			}
		}
		// Progress is text beside tool calls; no tool exists only to talk.
		if strings.Contains(prompts[mode], "Use reply") || strings.Contains(prompts[mode], "reply does not finish") {
			t.Errorf("%s prompt still steers progress into a reply tool", mode)
		}
	}
	for _, category := range []string{"researcher", "crafter", "errand"} {
		if strings.Contains(prompts[category], "<activity_communication>") {
			t.Errorf("%s leaf prompt must report to parent", category)
		}
	}
	if !strings.Contains(prompts["researcher"], "Do not edit files.") || strings.Contains(prompts["errand"], "<planning_contract>") {
		t.Fatal("child category boundaries changed")
	}
}

func TestWholeProjectGuidanceContractInEveryExecutionMode(t *testing.T) {
	dir := t.TempDir()
	const content = "fixture repository policy body"
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	prompts := map[string]string{
		"solo":         BuildRoot(RootOptions{WorkDir: dir, Model: "other-model"}),
		"orchestrator": BuildRoot(RootOptions{MultiAgent: true, WorkDir: dir, Model: "gpt-6-sol"}),
	}
	for _, category := range []string{"researcher", "crafter", "errand"} {
		child, _ := BuildChild(ChildOptions{Category: category, WorkDir: dir, Model: "gpt-6-sol"})
		prompts[category] = child
	}
	for name, text := range prompts {
		t.Run(name, func(t *testing.T) {
			if strings.Count(text, ProjectGuidanceContract) != 1 || !strings.Contains(text, "Before the first project-specific model request") ||
				!strings.Contains(text, "AGENTS.md") || !strings.Contains(text, "CLAUDE.md") || !strings.Contains(text, "SOUL.md") ||
				!strings.Contains(text, "bounded complete-source chunks") || !strings.Contains(text, "not mandatory prompt cargo") {
				t.Fatal("prompt does not require complete scoped project guidance before work")
			}
			if strings.Contains(text, content) {
				t.Fatal("pure prompt assembly performed filesystem I/O")
			}
			for _, required := range []string{"source hashes", "Reading supplied content satisfies", "Avoid redundant discovery", "searches for additional scopes", "exact-source reads", "guidance-file audits or edits remain available"} {
				if !strings.Contains(text, required) {
					t.Errorf("guidance intake contract missing %q", required)
				}
			}
		})
	}
}

func TestPlanningAndOperatingModeContracts(t *testing.T) {
	orchestrator := BuildRoot(RootOptions{MultiAgent: true, WorkDir: "/tmp/workspace"})
	for _, required := range []string{"update_plan", "get_plan", "omit unchanged objective/status/steps", "Crude tracks plan revisions", "not a notepad", "Statuses are declarative, not execution gates", "cancel, reopen, retry, or reorder", "On every new human message", "After compaction", "agent_start", "agent_wait", "never as routine polling"} {
		if !strings.Contains(orchestrator, required) {
			t.Fatalf("orchestrator prompt missing %q", required)
		}
	}
	for _, removed := range []string{"mark_step_complete", "mark_step_doing", "report_blocker", "max_steps", "wait=true", "wait=false"} {
		if strings.Contains(orchestrator, removed) {
			t.Fatalf("orchestrator prompt still carries %q", removed)
		}
	}
	solo := BuildRoot(RootOptions{WorkDir: `/tmp/<workspace>&one`})
	if !strings.Contains(solo, `<operating_mode type="solo">`) || strings.Contains(solo, `<operating_mode type="orchestrator">`) ||
		!strings.Contains(solo, `/tmp/&lt;workspace&gt;&amp;one`) {
		t.Fatalf("solo XML contract = %q", solo)
	}
	researcher, _ := BuildChild(ChildOptions{Category: "researcher", WorkDir: "/tmp/workspace"})
	errand, _ := BuildChild(ChildOptions{Category: "errand", WorkDir: "/tmp/workspace"})
	if !strings.Contains(researcher, "<planning_contract>") || strings.Contains(errand, "<planning_contract>") {
		t.Fatal("child planning contract does not match tool availability")
	}
}

func TestRootPromptEnvironmentIsStableAndModelNeutral(t *testing.T) {
	first := BuildRoot(RootOptions{MultiAgent: true, Model: "gpt-6-sol", Shell: command.Shell{ID: "bash", Label: "Bash", Path: "/bin/cache-prefix-one", Syntax: command.SyntaxPOSIX}})
	second := BuildRoot(RootOptions{MultiAgent: true, Model: "claude-opus", Shell: command.Shell{ID: "bash", Label: "Bash", Path: "/bin/cache-prefix-two", Syntax: command.SyntaxPOSIX}})
	if first == second {
		t.Fatal("stable environment changes were not reflected")
	}
	for _, text := range []string{first, second} {
		for _, volatile := range []string{"<date>", "<git>", "<directory>"} {
			if strings.Contains(text, volatile) {
				t.Fatalf("cacheable prompt contains volatile field %q", volatile)
			}
		}
	}
	t.Setenv("SHELL", "/bin/cache-prefix-one")
	gpt := BuildRoot(RootOptions{MultiAgent: true, WorkDir: "/workspace", Model: "gpt-6-sol"})
	claude := BuildRoot(RootOptions{MultiAgent: true, WorkDir: "/workspace", Model: "claude-opus"})
	if gpt != claude {
		t.Fatal("model family forked the canonical behavioral prompt")
	}
}

func TestPromptAdvertisesExactCrossPlatformTempDirectoryAndBoundedOutputPolicy(t *testing.T) {
	tempDir := filepath.Join(t.TempDir(), "agent <temp>&logs")
	root := BuildRoot(RootOptions{WorkDir: t.TempDir(), TempDir: tempDir})
	child, _ := BuildChild(ChildOptions{Category: "crafter", WorkDir: t.TempDir(), TempDir: tempDir})
	for name, text := range map[string]string{"root": root, "child": child} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(text, "<temporary_directory>") ||
				!strings.Contains(text, "CRUDE_TEMP_DIR") ||
				!strings.Contains(text, XMLText(tempDir)) ||
				!strings.Contains(text, "never drain a huge log into context") {
				t.Fatalf("prompt lacks temp/output contract: %s", text)
			}
		})
	}
}

func TestCollaborationEventMarksRareRunningAgentBroadcast(t *testing.T) {
	rendered := CollaborationEvent(CollaborationEventData{
		Origin: "peer", EventID: "event-1", ThreadID: "thread-1",
		SenderID: "agent-a", SenderName: "Asha", Kind: "peer_note",
		Body: "Stop before publishing stale output.", Broadcast: true,
	})
	for _, want := range []string{`broadcast="true"`, "active attached runs", "do not rebroadcast"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("broadcast event missing %q: %s", want, rendered)
		}
	}
}

// The workspace-agent slot differs only by role: Errand gets its own contract
// naming the question tool as its channel to the user; every other root learns
// that Errand exists and how to reach it. Nothing else changes.
func TestWorkspaceAgentContractIsOnlyInErrandRootPrompt(t *testing.T) {
	plain := BuildRoot(RootOptions{WorkDir: "/workspace"})
	errand := BuildRoot(RootOptions{WorkDir: "/workspace", WorkspaceAgent: true, CrudeVersion: "1.4.0"})
	if strings.Contains(plain, "<workspace_agent>") {
		t.Fatal("an ordinary root prompt carries the workspace-agent contract")
	}
	if strings.Contains(errand, "<workspace_agent_peer>") {
		t.Fatal("Errand's root prompt carries the peer note instead of its own contract")
	}
	if !strings.Contains(errand, WorkspaceAgentFor("1.4.0")) || !strings.Contains(errand, "question tool") {
		t.Fatal("Errand's root prompt does not name the question tool as its channel")
	}
	if !strings.Contains(plain, WorkspaceAgentPeer) || !strings.Contains(plain, "agent_list") {
		t.Fatal("an ordinary root prompt does not tell the agent how to reach Errand")
	}
	// The slot is the only difference: swapping each role's section yields the
	// same remaining prompt.
	if strings.Replace(errand, WorkspaceAgentFor("1.4.0"), "", 1) != strings.Replace(plain, WorkspaceAgentPeer, "", 1) {
		t.Fatal("the workspace-agent flag changed more than its own section")
	}
}

// Errand knows where Crude lives and which build it runs, so it can point the
// user to the project. Crude's core updates itself, so Errand neither checks
// for releases nor announces them: one owner tells the user about updates.
func TestErrandKnowsCrudeProjectAndBuild(t *testing.T) {
	errand := BuildRoot(RootOptions{WorkDir: "/workspace", WorkspaceAgent: true, CrudeVersion: "1.4.0"})
	for _, want := range []string{"https://github.com/opencrude/crude", "https://opencrude.github.io", `<build version="1.4.0"/>`, "Crude installs its own updates", "Application Settings > General > Updates", "Do not check for new releases"} {
		if !strings.Contains(errand, want) {
			t.Errorf("Errand's prompt lacks %q", want)
		}
	}
	for _, unwanted := range []string{"releases/latest", "update command for their system"} {
		if strings.Contains(errand, unwanted) {
			t.Errorf("Errand's prompt still asks it to check or announce releases: %q", unwanted)
		}
	}
	if plain := BuildRoot(RootOptions{WorkDir: "/workspace", CrudeVersion: "1.4.0"}); strings.Contains(plain, "<crude_project>") {
		t.Fatal("an ordinary root carries Errand's Crude project rules")
	}
}
