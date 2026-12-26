package harness

import (
	"context"
	"os"
	"testing"
	"time"

	"crude/agent/provider"
)

// Cline says that it takes pictures, and drops the ones in a prompt. Crude then
// treats it as a program that takes none, so its model gets the path of the file.
func TestProgramThatDropsPicturesGetsTheirFiles(t *testing.T) {
	address, err := provider.ParseAgentAddress("acp:cline")
	if err != nil {
		t.Fatal(err)
	}
	setup, err := provider.OwnAgentSetup(address)
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	for _, drops := range []bool{setup.NoPictures, false} {
		command := Command{Path: self, Env: []string{fakeAgentEnv + "=1", fakeLogEnv + "=" + t.TempDir() + "/log"}, NoPictures: drops}
		proc, err := startProcess(ctx, "cline", command, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if got := proc.init.AgentCapabilities.PromptCapabilities.Image; got == drops {
			t.Errorf("a program that drops pictures = %v takes pictures = %v", drops, got)
		}
		if err := proc.close(); err != nil {
			t.Log(err)
		}
	}
	if !setup.NoPictures {
		t.Error("Cline is not marked")
	}
}
