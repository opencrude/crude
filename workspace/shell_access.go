package workspace

import "crude/workspace/commandrun"

// ShellManager resolves a live agent on the actor before work leaves it.
func (w *Workspace) ShellManager(id string) *commandrun.Manager {
	if s := w.sessionForAgent(id); s != nil && s.backend != nil {
		return s.backend.ShellManager(id)
	}
	return nil
}
