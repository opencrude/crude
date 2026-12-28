package core

import (
	"context"
	"crude/types/usertext"

	"crude/core/coreprotocol"
)

// RangeFunc reads a part of one file that the core allowed the shell to read.
type RangeFunc func(ctx context.Context, offset, limit int64, version string) (data []byte, total int64, current string, err error)

// PDFReader answers a shell's question about the PDF file that read reads. key
// names the file for documents that stay open between two questions.
type PDFReader func(ctx context.Context, key string, read RangeFunc, question []byte) (answer, picture []byte, err error)

// SetPDFReader installs the PDF engine. Call it before the first client.
func (r *Runtime) SetPDFReader(reader PDFReader) { r.pdf = reader }

// readPDF asks the engine. The file is read as for any ranged read: inside the
// workspace, or outside it when the shell says so.
func (r *Runtime) readPDF(ctx context.Context, root string, in coreprotocol.PDFRequest) (coreprotocol.PDFReply, error) {
	if r == nil || r.pdf == nil {
		return coreprotocol.PDFReply{}, coreprotocol.NewFault("unsupported", usertext.InputError("This Crude cannot read PDF files."))
	}
	read := func(ctx context.Context, offset, limit int64, version string) ([]byte, int64, string, error) {
		got, err := readFileRange(ctx, root, coreprotocol.FileRangeRequest{Path: in.Path, External: in.External,
			Offset: offset, Limit: int(min(limit, coreprotocol.MaxRangeRead)), Version: version})
		return got.Data, got.Total, got.Version, err
	}
	// The first read also checks the path again for a document that is open.
	if _, _, _, err := read(ctx, 0, 1, ""); err != nil {
		return coreprotocol.PDFReply{}, err
	}
	answer, picture, err := r.pdf(ctx, root+"\x00"+in.Path, read, in.Question)
	return coreprotocol.PDFReply{Answer: answer, Picture: picture}, err
}
