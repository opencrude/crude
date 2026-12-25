package imagepreview

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync/atomic"
	"syscall/js"
	"time"

	"crude/internal/webhelper"
)

// A browser runs the same renderers in helper workers. The page loads a
// renderer when a document first needs it and keeps it for the next time.

// loadTimeout bounds the first load of a renderer. A slow phone connection
// needs minutes for the larger ones, and the parts that arrived are kept.
const loadTimeout = 15 * time.Minute

type wasmCodec struct {
	file   string
	helper webhelper.Helper
	ids    atomic.Int64
}

var (
	svgCompiler     = &wasmCodec{file: "svg.wasm"}
	mermaidCompiler = &wasmCodec{file: "mermaid.wasm"}
	typstCompiler   = &wasmCodec{file: "typst.wasm"}
	assets          webhelper.Helper
)

// WarmSVG loads the renderer of formulas and drawings. The browser owns the
// compiled code, so there is no cache directory.
func WarmSVG(ctx context.Context, _ string) error { return svgCompiler.warm(ctx) }

func (c *wasmCodec) warm(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, loadTimeout)
	defer cancel()
	_, err := c.helper.Call(ctx, "warm", c.file)
	return err
}

func (c *wasmCodec) instantiate(ctx context.Context, timeout error) (*svgDocument, error) {
	g := &helperGuest{codec: c, id: int(c.ids.Add(1))}
	if _, err := c.helper.Call(ctx, "open", g.id, c.file); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("cannot open the SVG image")
	}
	work, cancel := context.WithTimeoutCause(ctx, drawTimeout, timeout)
	return &svgDocument{ctx: work, cancel: cancel, module: g}, nil
}

// helperGuest is one renderer instance in a helper worker.
type helperGuest struct {
	codec *wasmCodec
	id    int
}

func (g *helperGuest) call(ctx context.Context, name string, args ...uint64) (uint64, error) {
	values := make([]any, len(args))
	for i, arg := range args {
		values[i] = js.Global().Get("BigInt").Invoke(strconv.FormatUint(arg, 10))
	}
	result, err := g.codec.helper.Call(ctx, "call", g.id, name, values)
	if err != nil {
		if err.Error() == "no export" {
			return 0, errNoExport
		}
		return 0, err
	}
	return strconv.ParseUint(result.String(), 10, 64)
}

func (g *helperGuest) read(ptr, n uint32) ([]byte, bool) {
	result, err := g.codec.helper.Call(context.Background(), "read", g.id, int(ptr), int(n))
	if err != nil {
		return nil, false
	}
	data := webhelper.Copy(result)
	return data, len(data) == int(n)
}

func (g *helperGuest) write(ptr uint32, data []byte) bool {
	_, err := g.codec.helper.Call(context.Background(), "write", g.id, int(ptr), webhelper.Bytes(data))
	return err == nil
}

func (g *helperGuest) font(d *svgDocument, file font) error {
	// The first use loads the font, which is not drawing time.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(d.ctx), loadTimeout)
	defer cancel()
	_, err := g.codec.helper.Call(ctx, "font", g.id, file.file)
	return err
}

func (g *helperGuest) size() uint32 {
	result, err := g.codec.helper.Call(context.Background(), "size", g.id)
	if err != nil {
		return 0
	}
	return uint32(result.Int())
}

func (g *helperGuest) close() {
	go func() { _, _ = g.codec.helper.Call(context.Background(), "close", g.id) }()
}

var (
	sansFont            = font{file: "DejaVuSans.ttf"}
	sansBoldFont        = font{file: "DejaVuSans-Bold.ttf"}
	sansObliqueFont     = font{file: "DejaVuSans-Oblique.ttf"}
	sansBoldObliqueFont = font{file: "DejaVuSans-BoldOblique.ttf"}
	monoFont            = font{file: "DejaVuSansMono.ttf"}
	serifFont           = font{file: "DejaVuSerif.ttf"}
)

// hasBundledPackage reports a Typst package that comes with Crude.
func hasBundledPackage(archive string) bool {
	_, found := slices.BinarySearch(bundledPackageNames, archive)
	return found
}

func bundledPackage(ctx context.Context, archive string) ([]byte, error) {
	result, err := assets.Call(ctx, "file", archive)
	if err != nil {
		return nil, err
	}
	return webhelper.Copy(result), nil
}
