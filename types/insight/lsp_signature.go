package insight

import "crude/types/usertext"

// ErrSignatureHelpUnsupported means the selected server does not offer signatures.
const ErrSignatureHelpUnsupported = usertext.InputError("This language server does not show parameter information.")

// LSPSignatureHelp is detached parameter information for an exact synchronized
// source. It is provider evidence, not proof of complete project context.
type LSPSignatureHelp struct {
	Boundary        Boundary // filled only by the authoritative workspace coordinator
	Signatures      []LSPSignature
	ActiveSignature int
	Original        []byte // exact bounded server result for signature retrigger context
}

type LSPSignature struct {
	Label         string
	Documentation string
	// DocumentationMarkdown reports Markdown documentation; otherwise it is
	// plain text.
	DocumentationMarkdown bool
	Parameters            []LSPSignatureParameter
	ActiveParameter       int // -1 when the signature has no parameters
}

// Label is the provider's text, or the exact substring selected by its UTF-16
// offsets. Offsets are never terminal columns, and are not exported for editing.
type LSPSignatureParameter struct {
	Label                 string
	Documentation         string
	DocumentationMarkdown bool
}
