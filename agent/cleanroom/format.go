package cleanroom

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

// Paths inside the virtual machine. The host mounts three folders read-only
// under GuestMount; the guest copies the project to GuestWorkspace on its
// first start and keeps its own state under GuestState.
const (
	GuestMount     = "/crude"
	GuestBin       = GuestMount + "/bin"
	GuestProgram   = GuestBin + "/crude"
	GuestConfig    = GuestMount + "/config"
	GuestSource    = GuestMount + "/source"
	GuestWorkspace = "/workspace"
	GuestState     = "/var/lib/crude-clean-room"
)

// GuestHelperFlag starts the guest launcher. Its first argument names the
// operation: GuestServe or GuestChanges.
const GuestHelperFlag = "--clean-room-guest"

// Guest launcher operations.
const (
	// GuestServe prepares the workspace on the first start, starts the model
	// relay forwarder and serves Crude over ACP on the standard streams.
	GuestServe = "serve"
	// GuestChanges writes the clean room's changes as one ChangeSet in JSON.
	GuestChanges = "changes"
)

// RoomFileName is the room description in GuestConfig, and GuestConfigFile
// the guest's Crude configuration beside it.
const (
	RoomFileName    = "room.json"
	GuestConfigFile = "config.json"
)

// RoomVersion is the version of RoomFile and ChangeSet. A guest refuses a
// room of another version: host and guest always run the same Crude build.
const RoomVersion = 1

// RoomFile tells the guest launcher how the host set up its clean room.
type RoomFile struct {
	Version int `json:"version"`
	// RelayPort is the guest's loopback port of the model relay. Its accounts
	// send their requests to http://127.0.0.1:RelayPort/.
	RelayPort int `json:"relay_port"`
	// VsockPort is the host's model relay, reached at host CID 2.
	VsockPort uint32 `json:"vsock_port"`
}

// Change kinds.
const (
	ChangeAdd    = "add"
	ChangeModify = "modify"
	ChangeDelete = "delete"
)

// Change is one file that differs in the clean room from what the guest
// copied in. Paths use forward slashes, relative to the workspace.
type Change struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
	// Base is the SHA-256 of the bytes that the guest copied in, for a
	// modified or deleted file. The host refuses to bring a change back over
	// a file whose bytes changed on the host since then.
	Base string `json:"base,omitempty"`
	// Data is the file's new content, for an added or modified file.
	Data []byte `json:"data,omitempty"`
	// Executable reports that the new file is executable.
	Executable bool `json:"executable,omitempty"`
}

// Skipped is a changed path that the guest did not include, with the reason.
type Skipped struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// ChangeSet is the answer of GuestChanges.
type ChangeSet struct {
	Version int       `json:"version"`
	Changes []Change  `json:"changes"`
	Skipped []Skipped `json:"skipped,omitempty"`
}

// Limits of one change set. The guest skips a larger file and says so; the
// host refuses a larger answer.
const (
	MaxChangeFileBytes = 16 << 20
	MaxChangeSetBytes  = 192 << 20
)

// ValidPath reports whether a guest path is a relative, clean, forward-slash
// path inside the workspace. The host checks every path it receives with it:
// a path from the guest is untrusted input.
func ValidPath(name string) error {
	switch {
	case name == "", name == ".":
		return errors.New("the path is empty")
	case strings.ContainsAny(name, "\x00\\"):
		return fmt.Errorf("the path %q holds a character that a workspace path cannot hold", name)
	case strings.HasPrefix(name, "/"):
		return fmt.Errorf("the path %q is not relative to the workspace", name)
	case path.Clean(name) != name:
		return fmt.Errorf("the path %q is not clean", name)
	case name == ".." || strings.HasPrefix(name, "../"):
		return fmt.Errorf("the path %q leaves the workspace", name)
	}
	if len(name) >= 2 && name[1] == ':' {
		return fmt.Errorf("the path %q names a drive", name)
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.EqualFold(part, ".git") {
			return fmt.Errorf("the path %q is inside Git's own folder", name)
		}
	}
	return nil
}
