package workspace

import "crude/types/setting"

// ErrandPolicy reads the immutable projection without inspecting the DB or
// cloning accounts. The workspace owner alone advances its generation.
func (w *Workspace) ErrandPolicy() setting.ErrandPolicy {
	if w != nil {
		if current := w.errandPolicy.Load(); current != nil {
			return *current
		}
	}
	p := setting.ResolveErrandPolicy(setting.App{})
	p.Generation = 1
	return p
}

func (w *Workspace) publishErrandPolicy(effective setting.App) {
	next := setting.ResolveErrandPolicy(effective)
	previous := w.ErrandPolicy()
	next.Generation = previous.Generation
	if w.errandPolicy.Load() == nil || next != previous {
		next.Generation++
		w.errandPolicy.Store(&next)
	}
	w.Collaboration.SetAttention(next.Generation, next.Investigation && !next.Quiet)
}

func (w *Workspace) invalidateErrandPolicy() {
	current := w.ErrandPolicy()
	current.Generation++
	current.Quiet = true
	w.errandPolicy.Store(&current)
	w.Collaboration.SetAttention(current.Generation, false)
}
