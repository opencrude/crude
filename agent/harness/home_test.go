package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"crude/agent/provider"
)

func TestShareHomeKeepsThePersonsFolder(t *testing.T) {
	person, dir := t.TempDir(), t.TempDir()
	t.Setenv("AGENT_HOME", person)
	source := filepath.Join(person, ".agent")
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	settings := "{\n // mine\n \"theme\": \"dark\", \"auth\": {\"type\": \"browser\", \"keep\": 1}\n}"
	write(filepath.Join(source, "settings.json"), settings)
	write(filepath.Join(source, "MEMORY.md"), "remember")
	write(filepath.Join(source, "skills", "one", "SKILL.md"), "skill")
	home := provider.AgentHome{Env: "AGENT_HOME", Name: ".agent", Changes: map[string]map[string]any{
		"settings.json": {"auth": map[string]any{"type": "key"}},
	}}
	target := filepath.Join(dir, ".agent")
	for range 2 {
		if err := shareHome(home, dir); err != nil {
			t.Fatal(err)
		}
	}
	var got struct {
		Theme string
		Auth  struct {
			Type string
			Keep int
		}
	}
	if err := json.Unmarshal([]byte(read(filepath.Join(target, "settings.json"))), &got); err != nil {
		t.Fatal(err)
	}
	if got.Theme != "dark" || got.Auth.Type != "key" || got.Auth.Keep != 1 {
		t.Fatalf("settings %+v", got)
	}
	if read(filepath.Join(source, "settings.json")) != settings {
		t.Fatal("Crude changed the person's settings")
	}
	if read(filepath.Join(target, "MEMORY.md")) != "remember" || read(filepath.Join(target, "skills", "one", "SKILL.md")) != "skill" {
		t.Fatal("the person's files are not there")
	}

	// A session that the agent writes is in the person's folder too.
	write(filepath.Join(target, "skills", "two", "SKILL.md"), "new")
	if read(filepath.Join(source, "skills", "two", "SKILL.md")) != "new" {
		t.Fatal("the folder is a copy")
	}

	// Files that the person replaces or adds are there at the next start.
	if err := os.Remove(filepath.Join(source, "MEMORY.md")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(source, "MEMORY.md"), "changed")
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(filepath.Join(source, "MEMORY.md"), later, later); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(source, "commands", "x.toml"), "x")
	if err := shareHome(home, dir); err != nil {
		t.Fatal(err)
	}
	if read(filepath.Join(target, "MEMORY.md")) != "changed" || read(filepath.Join(target, "commands", "x.toml")) != "x" {
		t.Fatal("the change of the person is not there")
	}

	// Removing the agent's folder leaves the person's files alone.
	if err := os.RemoveAll(target); err != nil {
		t.Fatal(err)
	}
	if read(filepath.Join(source, "skills", "one", "SKILL.md")) != "skill" {
		t.Fatal("the removal followed a link")
	}
}

func TestShareHomeWithoutThePersonsFolder(t *testing.T) {
	t.Setenv("AGENT_HOME", filepath.Join(t.TempDir(), "none"))
	dir := t.TempDir()
	home := provider.AgentHome{Env: "AGENT_HOME", Name: ".agent", Changes: map[string]map[string]any{"settings.json": {"a": "b"}}}
	if err := shareHome(home, dir); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, ".agent", "settings.json")); err != nil || !json.Valid(data) {
		t.Fatalf("%q %v", data, err)
	}
}
