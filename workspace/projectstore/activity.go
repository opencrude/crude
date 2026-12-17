package projectstore

// Activity contains sampled facts for one retained workspace. An
// unobserved count is not a measured zero. It is never restored from catalog
// metadata or inferred from a shell's private buffers.
type Activity struct {
	Agents, Terminals, Unsaved ActivityCount
}

// ActivityCount is known only after the owning service was observed.
type ActivityCount struct {
	Value    int
	Observed bool
}

// Resource identifies one retained item. Path is the host path of a named
// document or the working directory of a terminal. No contents travel here.
type Resource struct {
	ID, Name, Path string
}

// Resources is a point-in-time inventory for one workspace, not catalog
// metadata. A busy service could not be sampled and must not appear empty.
type Resources struct {
	Documents, Terminals, Agents []Resource
	DocumentsBusy, TerminalsBusy bool
}
