package remote

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/shellport"
)

var _ shellport.PDFPages = (*Workspace)(nil)

// ReadPDF asks the PDF engine on the core host.
func (w *Workspace) ReadPDF(ctx context.Context, in coreprotocol.PDFRequest) (coreprotocol.PDFReply, error) {
	in.Path = w.CanonicalClientPath(in.Path)
	var out coreprotocol.PDFReply
	err := w.call(ctx, coreprotocol.ClientFilesPDF, &in, &out)
	return out, err
}
