package shellport

import (
	"context"

	"crude/core/coreprotocol"
)

// PDFPages asks the core's PDF engine about a file.
type PDFPages interface {
	ReadPDF(context.Context, coreprotocol.PDFRequest) (coreprotocol.PDFReply, error)
}
