package imagepreview

import (
	"context"
	"image"
	"time"

	"crude/internal/typstpkg"
)

// Sources retains work that precedes rasterization. Fitting a diagram at
// a new size does not recompile it; fitting a photo does not decode it twice.
// Only immutable output is shared, never a live WebAssembly instance.
type Sources struct {
	vectors  *Cache[vector]
	photos   *Cache[image.Image]
	packages *Cache[typstpkg.Files]
	asOf     time.Time // one Typst date snapshot per workspace cache lifetime
}

type vector struct {
	svg    []byte
	ascent float64
}

// NewSources creates the intermediate caches for one workspace.
func NewSources() *Sources {
	return &Sources{
		asOf:     time.Now(),
		vectors:  NewCache(16<<20, func(v vector) int64 { return int64(cap(v.svg)) }),
		photos:   NewCache(24<<20, pixelBytes),
		packages: NewCache(32<<20, func(f typstpkg.Files) int64 { return f.Size }),
	}
}

// Close drops the cached sources when the workspace is detached.
func (s *Sources) Close() {
	s.vectors.Close()
	s.photos.Close()
	s.packages.Close()
}

func (s *Sources) photo(ctx context.Context, data []byte) (image.Image, error) {
	decode := func(ctx context.Context) (image.Image, error) {
		pixels, _, err := decodeRaster(ctx, data, MaxFitPixels)
		return pixels, err
	}
	if s == nil {
		return decode(ctx)
	}
	return s.photos.Load(ctx, ContentKey(data), decode)
}

func (s *Sources) diagram(ctx context.Context, source string, theme MermaidTheme) ([]byte, error) {
	if s == nil {
		return MermaidSVG(ctx, source, theme)
	}
	v, err := s.vectors.Load(ctx, "mermaid:"+theme.Key()+TextKey(source), func(ctx context.Context) (vector, error) {
		svg, err := MermaidSVG(ctx, source, theme)
		return vector{svg: svg}, err
	})
	return v.svg, err
}

func (s *Sources) typst(ctx context.Context, document string, imports *TypstImports) ([]byte, float64, error) {
	if s == nil || imports != nil && imports.Scope == "" {
		return s.typstSVG(ctx, document, imports)
	}
	// The compiler input already includes width (only for display layout),
	// preamble, ink and inline baseline rules.
	key := "typst:" + imports.Key() + TextKey(document)
	v, err := s.vectors.Load(ctx, key, func(ctx context.Context) (vector, error) {
		svg, ascent, err := s.typstSVG(ctx, document, imports)
		return vector{svg, ascent}, err
	})
	if err != nil && imports != nil {
		s.vectors.Forget(key)
	}
	return v.svg, v.ascent, err
}
