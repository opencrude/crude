package viewmodel

import (
	"context"
	"sync/atomic"

	"crude/core/shellport"
	"crude/workspace/projectstore"
)

// workspacesFeature is the shell state of attaching to and switching between
// workspaces: the known workspace list, the attach request and the switch
// generation that fences stale results.
type workspacesFeature struct {
	sessions workspaceSessionCache
	// workspaceResumeID is the session the Workspace panel asked to resume;
	// its composer takes the keyboard once the session is shown.
	resumeID           string
	attachSequence     uint64
	attachCancel       context.CancelFunc
	attachPending      bool
	switchIntent       *remoteWorkspaceSwitchIntent
	switchPreparations map[*remoteWorkspacePreparation]struct{}
	infos              []projectstore.Info
	activity           workspaceActivityState
	listLoading        bool
	listError          string
	listCancel         context.CancelFunc
	switchGen          atomic.Uint64 // invalidates project-bound async callbacks
	openingEntry       shellport.Workspace
}
