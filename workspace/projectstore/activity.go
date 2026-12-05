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
