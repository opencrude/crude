package harness

import (
	"context"
	"errors"
	"io"
	"path"
	"strings"
	"sync"

	"crude/agent/provider"
)

// CleanRooms starts clean rooms: Crude itself, running in an isolated
// virtual machine with a copy of one workspace folder, and driven over ACP
// through the host's trampoline. The trampoline audits every message and
// refuses every request that would reach the host's files or terminals.
// Package cleanroom implements it; the core installs it with SetCleanRooms.
type CleanRooms interface {
	// Start starts the clean room of a workspace folder, or resumes it, and
	// returns the standard streams of the Crude agent that runs in it.
	// progress receives a short line before each slow step.
	Start(ctx context.Context, room CleanRoom, progress func(string)) (*Transport, error)
	// Models lists the models of the clean room's accounts without starting
	// the clean room.
	Models(ctx context.Context, room provider.CleanRoomAddress) ([]provider.ModelInfo, error)
}

// CleanRoom names one clean room: its address and the host workspace folder
// that it holds a copy of.
type CleanRoom struct {
	Address   provider.CleanRoomAddress
	Workspace string
}

// Transport is a running agent that Crude reaches through streams instead
// of a process that it started itself.
type Transport struct {
	// In and Out carry the ACP messages.
	In  io.WriteCloser
	Out io.ReadCloser
	// Stderr carries the agent's diagnostics. Nil means none.
	Stderr io.Reader
	// Stop ends the agent at once. Wait waits until it ended and releases
	// what it held.
	Stop func() error
	Wait func() error
	// Root is the workspace folder as the agent sees it. Crude sends it as
	// the session folder and shows the agent's paths relative to it.
	Root string
	// Name names the agent in messages.
	Name string
	// Refusals reports the guest's messages that the trampoline refused.
	// Crude shows each one as a failed step of the session's running turn,
	// so a refusal is never silent. Nil means none.
	Refusals <-chan Refusal
}

// Refusal is a guest message that the trampoline refused.
type Refusal struct {
	// Session is the ACP session that the message named, or empty.
	Session string
	// Text says what the guest asked for, in words for the person.
	Text string
}

var cleanRooms struct {
	sync.RWMutex
	rooms CleanRooms
}

// SetCleanRooms installs the clean room starter. Without one, a clean room
// account reports that clean rooms are not available.
func SetCleanRooms(rooms CleanRooms) {
	cleanRooms.Lock()
	cleanRooms.rooms = rooms
	cleanRooms.Unlock()
}

func installedCleanRooms() (CleanRooms, error) {
	cleanRooms.RLock()
	defer cleanRooms.RUnlock()
	if cleanRooms.rooms == nil {
		return nil, errCleanRoomsUnavailable
	}
	return cleanRooms.rooms, nil
}

var errCleanRoomsUnavailable = errors.New("clean rooms are not available in this Crude process")

// cleanRoomName names the clean room agent in messages.
const cleanRoomName = "The clean room"

// poolKey identifies the process that serves an address. A clean room holds
// one workspace folder, so each folder has its own.
func poolKey(address provider.AgentAddress, workspace string) string {
	key := address.String()
	if address.CleanRoom != nil {
		key += "\x00" + workspace
	}
	return key
}

// relativeToRoot shows a path of an agent that sees the workspace at root
// relative to the workspace. A path outside the workspace stays as it is.
func relativeToRoot(root, name string) string {
	if root == "" || name == "" {
		return name
	}
	clean := path.Clean(strings.ReplaceAll(name, "\\", "/"))
	if clean == root {
		return "."
	}
	if rest, ok := strings.CutPrefix(clean, strings.TrimSuffix(root, "/")+"/"); ok {
		return rest
	}
	return name
}
