package app

import (
	"context"
	"errors"

	"crude/core"
	"crude/core/coreprotocol"
	"crude/tui/pdfdoc"
)

// pdfReader draws PDF pages for shells that run in a browser.
func pdfReader(home string) core.PDFReader {
	var server pdfdoc.Server
	return func(ctx context.Context, key string, read core.RangeFunc, question []byte) (answer, picture []byte, err error) {
		pdfdoc.SetCacheDir(compiledCacheDirectory(home, "pdf-cache"))
		return server.Answer(ctx, key, func(ctx context.Context, offset, limit int64, version string) ([]byte, int64, string, error) {
			data, total, current, err := read(ctx, offset, limit, version)
			if fault, ok := errors.AsType[*coreprotocol.Fault](err); ok && fault.Code == coreprotocol.FaultFileChanged {
				err = pdfdoc.ErrChanged
			}
			return data, total, current, err
		}, question)
	}
}
