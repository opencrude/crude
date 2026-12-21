package viewmodel

import (
	"path/filepath"

	"crude/workspace/promptrefs"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/core/shellport"
	"crude/types/usertext"
)

// fileAttachmentsStoredMsg returns chosen files, stored as attachments of the
// target composer's session off Update, in the order they were chosen.
type fileAttachmentsStoredMsg struct {
	target     composerTarget
	store      promptrefs.SessionStore
	generation uint64
	refs       []sessiondb.Reference
	failures   []fileAttachmentFailure
}

type fileAttachmentFailure struct {
	name string
	err  error
}

func (m *App) localFileHost() bool {
	_, connected := m.ws.(shellport.ClientFiles)
	host, knownHost := m.ws.(shellport.LocalHostAuthority)
	return !connected || knownHost && host.LocalHost()
}

func fileAttachmentRequest(title string) sessiondb.CreateRequest {
	mime, isImage := provider.ImageMimeFromExt(filepath.Ext(title))
	kind := sessiondb.KindSelectedFile
	if isImage {
		kind = sessiondb.KindPastedImage
	} else {
		mime = "text/plain"
	}
	return sessiondb.CreateRequest{Kind: kind, Label: sessiondb.NamedReferenceLabel(title), Title: title, Mime: mime}
}

// attachFiles stores chosen files for the composer that opened Attach files.
// Reading the file and storing it (an RPC for a connected shell) never runs on
// Update; the result is dropped when that draft is gone.
func (m *App) attachFiles(target composerTarget, paths []string) tea.Cmd {
	store := target.store()
	if len(paths) == 0 || store == nil || !m.composerLive(target) {
		return nil
	}
	requests := make([]sessiondb.CreateRequest, 0, len(paths))
	local := m.localFileHost()
	for _, path := range paths {
		if path == "" {
			continue
		}
		req := fileAttachmentRequest(filepath.Base(path))
		req.FilePath = path
		if local {
			req.SourcePath = m.chatFilePath(path)
		}
		requests = append(requests, req)
	}
	result := fileAttachmentsStoredMsg{target: target, store: store, generation: m.workspaces.switchGen.Load()}
	return func() tea.Msg {
		for _, request := range requests {
			ref, err := store.CreateReference(request)
			if err != nil {
				result.failures = append(result.failures, fileAttachmentFailure{name: request.Title, err: err})
				continue
			}
			result.refs = append(result.refs, ref)
		}
		return result
	}
}

func (m *App) applyFileAttachments(msg fileAttachmentsStoredMsg) {
	if msg.generation != m.workspaces.switchGen.Load() || !m.composerLive(msg.target) || msg.target.store() != msg.store {
		// The draft is gone: remove the copies made for it.
		store, refs := msg.store, msg.refs
		m.runDetachedAsyncCmd(func() tea.Msg {
			for _, ref := range refs {
				_ = store.DeleteReference(ref.ID)
			}
			return nil
		})
		return
	}
	for _, ref := range msg.refs {
		msg.target.model.SetReferenceStore(msg.store)
		msg.target.model.AttachReference(ref)
	}
	if len(msg.refs) > 0 {
		m.composerChanged(msg.target)
	}
	for _, failure := range msg.failures {
		m.Feedback.NotifyErrorDetail(usertext.Join("Could not attach "+failure.name, usertext.Reason(failure.err), "Choose the file again"), usertext.Detail(failure.err))
	}
}
