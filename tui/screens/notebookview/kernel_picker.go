package notebookview

import (
	"slices"
	"strings"

	"crude/tui/ui"
	"crude/workspace/kernelruntime"
)

const (
	specItemPrefix  = "spec:"
	shutdownItem    = "shutdown"
	refreshItem     = "refresh"
	setupItem       = "setup"
	environmentItem = "environment"
	serverItem      = "server"
)

// KernelAction asks the shell for one shared prompt. Submit is bound to the
// notebook attachment that opened it and must run on the UI goroutine.
type KernelAction struct {
	Server, Setup bool
	Language      string
	Submit        func(string)
}

// SetKernelActionHandler connects the picker to the shell's prompt and Errand owners.
func (s *Screen) SetKernelActionHandler(fn func(KernelAction)) { s.configure = fn }

// SetRestartHandler connects the restart of a kernel to the shell's dialog. It
// must call restart on the UI goroutine when the person agrees.
func (s *Screen) SetRestartHandler(fn func(runAll bool, restart func())) { s.confirmRestart = fn }

type catalogMsg struct {
	id    ui.ComponentID
	epoch uint64
	specs []kernelruntime.Spec
	err   error
	added bool
}

func (s *Screen) refreshCatalog(req kernelruntime.SourceRequest) {
	k, service, id, post := s.k, s.kernels, s.ID(), s.post
	if k.refreshing || k.discovering || service == nil || s.closed {
		return
	}
	// An idle view may predate a kernel started by another shell. A plain
	// refresh must read the live inventory as well as installable specs.
	if req == (kernelruntime.SourceRequest{}) && s.kernel.id == "" && !k.starting && s.path != "" {
		k.refreshing = true
		k.discovered = false
		s.discover()
		s.refreshStatus()
		s.updateChooser()
		return
	}
	k.refreshing = true
	s.setMessage("Looking for kernels…", false)
	s.updateChooser()
	go func() {
		specs, err := service.KernelSpecs(k.ctx, req)
		post(catalogMsg{id: id, epoch: k.epoch, specs: specs, err: err, added: req.Environment != "" || req.ServerURL != ""})
	}()
}

func (s *Screen) applyCatalog(msg catalogMsg) {
	s.k.refreshing = false
	if msg.err != nil {
		s.closeChooser()
		s.setFailure("Cannot list kernels", msg.err)
		return
	}
	before := s.specs
	s.specs, s.specsErr = msg.specs, nil
	s.clearMessage()
	s.refreshStatus()
	if s.chooserOpen {
		s.updateChooser()
		if msg.added {
			s.focusNewSource(before)
		}
	}
}

// Offer the new source, but do not select it or run a cell on its behalf.
func (s *Screen) focusNewSource(before []kernelruntime.Spec) {
	seen := map[string]bool{"": true}
	for _, sp := range before {
		seen[sp.Source.ID] = true
	}
	var first string
	for _, sp := range s.specs {
		if seen[sp.Source.ID] {
			continue
		}
		if first == "" {
			first = specItem(sp)
		}
		if s.nb != nil && strings.EqualFold(s.nb.Language(), sp.Language) {
			first = specItem(sp)
			break
		}
	}
	for i, item := range s.chooser.Items() {
		if first != "" && item.ID == first {
			s.chooser.SelectIndex(i)
			return
		}
	}
}

func specItem(sp kernelruntime.Spec) string {
	if sp.Source.ID == "" {
		return specItemPrefix + sp.Name
	}
	return specItemPrefix + sp.Source.ID + ":" + sp.Name
}

func (s *Screen) openChooser() ui.EventResult {
	if s.kernels == nil {
		return ui.EventResult{Handled: true}
	}
	s.leaveEdit()
	s.chooserOpen = true
	if s.kernel.id == "" && s.k.discovered && !s.k.starting && !s.k.refreshing {
		s.refreshCatalog(kernelruntime.SourceRequest{})
	}
	s.updateChooser()
	s.dirty = true
	return focusResult(s.chooser.ID())
}

func (s *Screen) updateChooser() {
	busy := s.k.discovering || s.k.refreshing || s.k.starting
	current, matched := s.chooseSpec()
	items := []ui.ListItem{{Label: "Installed kernels", Header: true}}
	if s.k.discovering {
		items[0].Label = "Looking for kernels…"
	} else if s.specsErr != nil {
		items[0].Label = "Cannot list kernels"
	} else if len(s.specs) == 0 || s.specs[0].Source.ID != "" {
		items = nil
	}
	attached := s.kernel.id != ""
	activeSpec := func(sp kernelruntime.Spec) bool {
		return attached && s.kernel.source.ID == sp.Source.ID && s.kernel.spec == sp.Name
	}
	activeDetail := "Running"
	if s.kernel.state == kernelruntime.KernelDead {
		activeDetail = "Stopped"
	}
	if attached && !slices.ContainsFunc(s.specs, activeSpec) {
		detail := activeDetail
		name := s.kernelName()
		if s.kernel.source.Label != "" {
			name += " · " + s.kernel.source.Label
		}
		items = append([]ui.ListItem{{Label: "Current kernel", Header: true}, {ID: "current", Label: name, Detail: detail, Disabled: true}}, items...)
	}
	if !matched && !attached && !busy && s.configure != nil {
		items = append(items, ui.ListItem{ID: setupItem, Label: "Set up with Errand…"})
	}
	var last kernelruntime.Source
	finish := func() {
		if last.ID == "" {
			return
		}
		items = append(items, ui.ListItem{ID: "refresh:" + last.ID, Label: "Refresh", Disabled: busy}, ui.ListItem{ID: "forget:" + last.ID, Label: "Forget location", Disabled: busy || s.kernel.source.ID == last.ID})
	}
	for _, sp := range s.specs {
		if sp.Source != last {
			finish()
			last = sp.Source
			kind := "Environment"
			if last.Remote {
				kind = "Server"
			}
			items = append(items, ui.ListItem{Header: true, Label: kind + " · " + last.Label})
		}
		label, detail := sp.DisplayName, ""
		if label == "" {
			label = sp.Name
		}
		if activeSpec(sp) {
			detail = activeDetail
		} else if !attached && matched && specItem(current) == specItem(sp) {
			detail = "Selected"
		}
		items = append(items, ui.ListItem{ID: specItem(sp), Label: label, Detail: detail, Disabled: busy})
	}
	finish()
	items = append(items, ui.ListItem{Separator: true})
	if s.configure != nil {
		items = append(items, ui.ListItem{ID: environmentItem, Label: "Environment folder…", Disabled: busy}, ui.ListItem{ID: serverItem, Label: "Jupyter server…", Disabled: busy})
		if matched || attached {
			items = append(items, ui.ListItem{ID: setupItem, Label: "Set up with Errand…", Disabled: busy})
		}
	}
	items = append(items, ui.ListItem{ID: refreshItem, Label: "Refresh kernels", Disabled: busy})
	if s.kernel.id != "" {
		items = append(items, ui.ListItem{ID: shutdownItem, Label: "Shut down kernel"})
	}
	for i := range items {
		if items[i].Header {
			items[i].Label = " " + items[i].Label
		}
	}
	s.chooser.SetItemsStable(items)
	s.dirty = true
}

func (s *Screen) closeChooser() {
	if s.chooserOpen {
		s.chooserOpen = false
		s.dirty = true
	}
}

func (s *Screen) chooseKernel(id string) ui.EventResult {
	done := focusResult(s.ID())
	if kind, key, ok := strings.Cut(id, ":"); id == refreshItem || ok && (kind == "refresh" || kind == "forget") {
		var req kernelruntime.SourceRequest
		switch kind {
		case "refresh":
			req.Refresh = key
		case "forget":
			req.Forget = key
		}
		s.refreshCatalog(req)
		return focusResult(s.chooser.ID())
	}
	if id == environmentItem || id == serverItem || id == setupItem {
		if s.configure == nil || s.nb == nil {
			return done
		}
		k := s.k
		action := KernelAction{Setup: id == setupItem, Server: id == serverItem, Language: s.nb.Language()}
		if action.Setup {
			s.closeChooser()
		}
		action.Submit = func(value string) {
			if s.closed || k != s.k {
				return
			}
			if id == serverItem {
				s.refreshCatalog(kernelruntime.SourceRequest{ServerURL: value})
			} else {
				s.refreshCatalog(kernelruntime.SourceRequest{Environment: value})
			}
		}
		s.configure(action)
		if s.chooserOpen {
			return focusResult(s.chooser.ID())
		}
		return done
	}
	s.closeChooser()
	if id == shutdownItem {
		s.control(controlShutdown)
		return done
	}
	if s.nb == nil {
		return done
	}
	for _, sp := range s.specs {
		if specItem(sp) != id {
			continue
		}
		if s.kernel.id != "" && (s.kernel.spec != sp.Name || s.kernel.source.ID != sp.Source.ID) {
			s.setMessage("Shut down the current kernel first.", true)
			return done
		}
		s.clearMessage()
		s.choice = sp
		if sp.Source.ID == "" {
			if ks, ok := s.nb.Kernelspec(); !ok || ks.Name != sp.Name || ks.DisplayName != sp.DisplayName {
				s.nb.SetKernelspec(sp.Name, sp.DisplayName, sp.Language)
				s.edited()
			}
		}
		s.refreshStatus()
		break
	}
	return done
}
