package viewmodel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/core/coreclient"
	"crude/core/shellport"
	"crude/types/usertext"
)

// A connected reference replica streams the shell-local file. No local
// source path is ever sent to a different host as a server path.
type progressReferenceCreator interface {
	CreateReferenceWithProgress(context.Context, sessiondb.CreateRequest, func(int64, int64)) (sessiondb.Reference, error)
}

type desktopFileResult struct {
	drop        *desktopDrop
	index       int
	ref         sessiondb.Reference
	destination string
	err         error
}

type desktopOpenResult struct {
	drop   *desktopDrop
	folder bool
	err    error
}

func (m *App) inspectDroppedFiles(d *desktopDrop) tea.Cmd {
	return m.clientIOCommand(d.ctx, func(ctx context.Context) tea.Msg {
		result := desktopOpenResult{drop: d}
		for _, p := range d.paths {
			if ctx.Err() != nil {
				return nil
			}
			info, err := os.Stat(p)
			if err != nil {
				result.err = err
				break
			}
			if info.IsDir() && len(d.paths) == 1 {
				result.folder = true
				break
			}
			if !info.Mode().IsRegular() {
				result.err = errors.New("open folders separately from files")
				break
			}
		}
		return result
	})
}

func (m *App) applyDesktopOpen(msg desktopOpenResult) tea.Cmd {
	d := msg.drop
	if !d.current(m) {
		return nil
	}
	if msg.err != nil {
		m.failDesktopDrop(usertext.Join("Could not open the selection", usertext.Reason(msg.err), "Check the files and drop them again"))
		return nil
	}
	d.index = len(d.paths)
	m.cancelDesktopDrop()
	if msg.folder {
		return m.requestWorkspaceOpen(d.paths[0], "")
	}
	return m.openPaneFilesChecked(context.Background(), d.paths, d.group, true)
}

// Request and commit one item at a time. This bounds both ends even if the
// selection is larger than the entire upload quota. A stopped batch keeps
// completed items; no item is published from a prefix of its bytes.
func (m *App) nextDroppedFile(d *desktopDrop) tea.Cmd {
	d.sent.Store(0)
	d.total.Store(0)
	if t := d.transfer; t != nil && t.stream {
		d.phase = "Uploading"
		m.showDesktopDrop(d)
		return t.request(d.index+1, 0)
	}
	return m.storeDroppedFile(d, nil)
}

func (m *App) storeDroppedFile(d *desktopDrop, chunks [][]byte) tea.Cmd {
	name := filepath.Base(d.paths[d.index])
	source := d.paths[d.index]
	if chunks != nil {
		source = ""
	}
	importer, _ := m.ws.(shellport.FileImporter)
	result := desktopFileResult{drop: d, index: d.index}
	req := fileAttachmentRequest(name)
	req.FilePath = source
	if !d.remote {
		req.SourcePath = m.chatFilePath(source)
	}
	d.phase = "Copying"
	if d.operation == dropAttach {
		d.phase = "Attaching"
	}
	if d.remote {
		d.phase = "Uploading"
	}
	if chunks != nil {
		d.phase = "Saving"
	}
	m.showDesktopDrop(d)
	progress := func(done, total int64) { d.total.Store(total); d.sent.Store(done) }
	m.runDetachedAsyncCmd(func() tea.Msg {
		if d.ctx.Err() != nil {
			return nil
		}
		if chunks != nil {
			req.Data = bytes.Join(chunks, nil)
		}
		if d.operation == dropAttach {
			if store, ok := d.store.(progressReferenceCreator); ok {
				result.ref, result.err = store.CreateReferenceWithProgress(d.ctx, req, progress)
			} else {
				result.ref, result.err = d.store.CreateReference(req)
			}
			if d.ctx.Err() != nil && result.ref.ID != "" {
				_ = d.store.DeleteReference(result.ref.ID)
				return nil
			}
		} else {
			result.destination, result.err = importer.ImportFile(d.ctx, d.directory, name, source, req.Data, progress)
		}
		return result
	})
	return nil
}

func (m *App) applyDesktopFile(msg desktopFileResult) tea.Cmd {
	d := msg.drop
	if !d.current(m) || d.index != msg.index {
		if msg.ref.ID != "" {
			m.runDetachedAsyncCmd(func() tea.Msg { _ = d.store.DeleteReference(msg.ref.ID); return nil })
		}
		return nil
	}
	if _, uncertain := errors.AsType[*coreclient.UncertainError](msg.err); uncertain {
		// The receipt can still resolve to success. Do not retry this item
		// or advance a batch whose publication cannot be confirmed.
		m.cancelDesktopDrop()
		where := "the destination folder"
		if d.operation == dropAttach {
			where = "the session attachments"
		}
		m.Feedback.NotifyErrorDetail("Crude could not confirm the transfer. Check "+where+" before you try again.", usertext.Detail(msg.err))
		return nil
	}
	if msg.err != nil {
		d.failed = append(d.failed, filepath.Base(d.paths[d.index])+": "+usertext.Reason(msg.err))
	} else if d.operation == dropAttach {
		d.target.model.AttachReference(msg.ref)
		m.composerChanged(d.target)
	} else {
		d.imported = append(d.imported, msg.destination)
	}
	d.index++
	if d.index < len(d.paths) {
		return m.nextDroppedFile(d)
	}
	m.cancelDesktopDrop()
	if d.operation == dropAttach && d.index > len(d.failed) && d.target.prompt == nil && m.activeAgentTabID() != "" {
		m.setFocusInput()
	}
	if len(d.failed) > 0 {
		m.Feedback.NotifyErrorDetail(fmt.Sprintf("%d of %d files failed. %s", len(d.failed), d.index, d.failed[0]), strings.Join(d.failed, "\n"))
	} else if len(d.imported) > 0 {
		if len(d.imported) == 1 {
			m.Feedback.NotifyInfo("Saved " + m.treeRel(d.imported[0]) + ".")
		} else {
			m.Feedback.NotifyInfo(fmt.Sprintf("Saved %d files in %s.", len(d.imported), m.treeRel(d.directory)))
		}
	}
	if len(d.imported) > 0 {
		if d.operation == dropOpenRemote {
			return m.openPaneFilesChecked(context.Background(), d.imported, d.group, true)
		}
		if m.activity.view == activityFiles && m.sidebarHostVisible() {
			return m.beginUserTreeReveal(d.imported[len(d.imported)-1], m.paneOwner(0, d.group))
		}
	}
	return nil
}
