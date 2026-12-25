package tea

// A browser program runs on a page terminal that its host passes with
// WithInput, WithOutput and WithWindowSize. There is no console to prepare.
func (p *Program) initInput() error { return nil }

func (p *Program) listenForResize(done chan struct{}) { close(done) }

const suspendSupported = false

func suspendProcess() {}
