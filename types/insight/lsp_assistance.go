package insight

import "slices"

// LSPAssistanceCapabilities is the initialized server's editing contract and
// the last synchronized source/context for the exact open file. Reading this
// value never starts a server or sends a request.
type LSPAssistanceCapabilities struct {
	Producer Producer
	// ContextGeneration tracks this producer even while a changed document awaits synchronization.
	ContextGeneration   uint64
	SynchronizedSource  Source
	SynchronizedContext uint64
	Completion          bool
	CompletionTriggers  []string
	SignatureHelp       bool
	SignatureTriggers   []string
	SignatureRetriggers []string
	// Hover is true when the server answers textDocument/hover.
	Hover bool
}

// MatchesSynchronizedSource is an admission hint, not provider evidence. The
// request owner still validates its source, context and producer before publish.
func (c LSPAssistanceCapabilities) MatchesSynchronizedSource(source Source, context uint64) bool {
	return c.Producer.InstanceID != "" && context != 0 && c.SynchronizedContext == context && c.SynchronizedSource == source
}

func CloneLSPAssistance(in LSPAssistanceCapabilities) LSPAssistanceCapabilities {
	in.CompletionTriggers = slices.Clone(in.CompletionTriggers)
	in.SignatureTriggers = slices.Clone(in.SignatureTriggers)
	in.SignatureRetriggers = slices.Clone(in.SignatureRetriggers)
	return in
}

const (
	LSPCompletionInvoked           = 1
	LSPCompletionTriggerCharacter  = 2
	LSPCompletionTriggerIncomplete = 3
	LSPSignatureInvoked            = 1
	LSPSignatureTriggerCharacter   = 2
	LSPSignatureContentChange      = 3
)

// Zero TriggerKind is a normal invocation. Producer, when supplied, fences an
// automatic input intent against replacement of the observed server.
type LSPCompletionContext struct {
	Producer         Producer
	TriggerKind      int
	TriggerCharacter string
}

type LSPSignatureContext struct {
	Producer         Producer
	TriggerKind      int
	TriggerCharacter string
	IsRetrigger      bool
	// Exact prior server result, not reconstructed display text. Only the
	// adapter encodes it as activeSignatureHelp after bounded validation.
	ActiveSignatureHelp []byte
}
