package cleanroomtest

import (
	"context"
	"io"

	"github.com/Microsoft/go-winio"
)

func dial(ctx context.Context, pipe string) (io.ReadWriteCloser, error) {
	return winio.DialPipeContext(ctx, pipe)
}
