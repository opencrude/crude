package viewmodel

import (
	"context"
	"sync/atomic"

	"crude/core/shellport"
	"crude/tui/rendering"
	"crude/tui/ui"
	"crude/workspace/projectstore"
)

// workspacesFeature is the shell state of attaching to and switching between
// workspaces: the known workspace list, the attach request and the switch
// generation that fences stale results.
type workspacesFeature struct {
	sessions   workspaceSessionCache
	labelRoot  string
	labelPaths *rendering.ProjectPaths
	// workspaceResumeID is the session the Workspace panel asked to resume;
	// its composer takes the keyboard once the session is shown.
	resumeID       string
	attachSequence uint64
	attachCancel   context.CancelFunc
	attachPending  bool
	switchIntent   *remoteWorkspaceSwitchIntent
	// A resource picked before attachment takes precedence over the
	// destination's remembered view and its first agent publication.
	resourceArrival    *workspaceResourceTarget
	switchPreparations map[*remoteWorkspacePreparation]struct{}
	infos              []projectstore.Info
	activity           workspaceActivityState
	listLoading        bool
	listError          string
	listCancel         context.CancelFunc
	switchGen          atomic.Uint64 // invalidates project-bound async callbacks
	openingEntry       shellport.Workspace
}

// fileLabels uses the attached host's root, never the shell's working
// directory. A worker can take the immutable paths, but owns its own tokens.
func (m *App) fileLabels() ui.FileLabels {
	var root string
	if m.ws != nil {
		root = m.ws.RootPath()
	}
	if m.workspaces.labelRoot != root {
		m.workspaces.labelRoot = root
		m.workspaces.labelPaths = rendering.NewProjectPaths(root)
	}
	labels := ui.FileLabels{Paths: m.workspaces.labelPaths}
	if m.rootHost != nil {
		labels.Tokens = m.rootHost.Tokens()
	}
	return labels
}
