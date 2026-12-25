package imagepreview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path"
	"strings"
	"time"

	"crude/insight/catalog"
	"crude/internal/typstpkg"
)

// TypstImports describes the capabilities of one document's preview. Scope
// includes the base folder and the host's file and permission generation.
// An empty scope disables vector reuse. No callback is installed in Wasm.
type TypstImports struct {
	Scope string
	// Folder is the document's folder below the project root, with forward
	// slashes. Relative paths start there. It is empty for the root itself.
	Folder  string
	Package func(context.Context, string) ([]byte, error)
	// File reads a file by its path from the project root.
	File func(context.Context, string) ([]byte, error)
	// PicturesOnly refuses every file that is not a picture. It is for a
	// document whose own code is not trusted, but whose pictures show.
	PicturesOnly bool
}

// Key separates authorized file previews from isolated chat and notebooks.
func (i *TypstImports) Key() string {
	if i == nil {
		return "isolated:"
	}
	return "files:" + TextKey(i.Scope)
}

// The compiler, not a second parser, discovers dependencies. Each pass
// requests one missing root. Compilation has one shared execution budget;
// fetching a dependency on a slow link does not consume that budget.
func (s *Sources) renderTypst(ctx context.Context, doc *svgDocument, source string, imports *TypstImports, portable *bool) (uint64, error) {
	const maxInputs = 256
	var loaded []typstpkg.Files
	asOf := time.Now()
	if s != nil {
		asOf = s.asOf
	}
	_, offset := asOf.Zone()
	seen := map[string]bool{}
	var size int64
	files := 0
	if imports != nil && imports.Folder != "" {
		if err := doc.input([]byte(imports.Folder)); err != nil {
			return 0, err
		}
		if _, err := doc.call("set_folder"); err != nil {
			return 0, err
		}
	}
	for {
		if err := doc.input([]byte(source)); err != nil {
			return 0, err
		}
		n, err := doc.call("render", uint64(asOf.Unix()), uint64(uint32(offset)))
		if err != nil || n != math.MaxUint32 {
			return n, err
		}
		length, err := doc.call("input_len")
		if err != nil {
			return 0, err
		}
		request := doc.message()
		if length > 512 || seen[request] || len(seen) >= maxInputs {
			return 0, &TypstError{"too many or invalid dependencies"}
		}
		seen[request] = true
		deadline, _ := doc.ctx.Deadline()
		remaining := time.Until(deadline)
		doc.cancel()
		spec, unit, err := s.typstInput(ctx, request, source, loaded, imports, portable)
		if err != nil {
			return 0, err
		}
		size += unit.Size
		files += len(unit.Data)
		if size > typstpkg.MaxBytes || files > typstpkg.MaxFiles {
			return 0, &TypstError{"the imported files are too large"}
		}
		loaded = append(loaded, unit)
		doc.ctx, doc.cancel = context.WithTimeoutCause(ctx, remaining, errors.New("the Typst part took too long to draw"))
		// A retained compiler has no mounted files at the start of the job.
		// Reattach parsed bundled files only after THIS request passed
		// literal-import, authority, size and count checks above.
		if *portable && spec != "" {
			if err := doc.input([]byte(spec)); err != nil {
				return 0, err
			}
			mounted, err := doc.call("mount_bundle")
			if err != nil {
				return 0, err
			}
			if mounted != 0 {
				if mounted != uint64(len(unit.Data)) {
					return 0, &TypstError{"incomplete bundled package"}
				}
				continue
			}
		}
		for name, data := range unit.Data {
			input := append([]byte(spec+"\x00"+name+"\x00"), data...)
			if err := doc.input(input); err != nil {
				return 0, err
			}
			ok, err := doc.call("add_file")
			if err != nil {
				return 0, err
			}
			if ok != 1 {
				return 0, &TypstError{"invalid package file"}
			}
		}
	}
}

func (s *Sources) typstInput(ctx context.Context, request, source string, loaded []typstpkg.Files, imports *TypstImports, portable *bool) (string, typstpkg.Files, error) {
	var empty typstpkg.Files
	if name, local := strings.CutPrefix(request, "/"); local {
		// The part can use every project file that the document can: pictures,
		// data and code. An absolute OS path and a hidden file, which often
		// holds secrets, are not part of the project for a preview.
		if imports == nil || imports.File == nil || !fs.ValidPath(name) || strings.ContainsAny(name, ":\\\x00") || strings.HasPrefix(name, ".") || strings.Contains(name, "/.") {
			return "", empty, &TypstError{"this preview cannot read " + name}
		}
		if imports.PicturesOnly && catalog.PreviewTypst.InputForPath(name) != catalog.InputPicture {
			return "", empty, &TypstError{"this preview cannot read " + name + ". Open the document in a trusted workspace"}
		}
		*portable = false
		data, err := imports.File(ctx, name)
		if err != nil && imports.Folder != "" && ctx.Err() == nil {
			// The Typst command line uses the document's folder as the root by
			// default, so "/figures/a.png" can also mean a file beside it.
			if beside, retryErr := imports.File(ctx, path.Join(imports.Folder, name)); retryErr == nil {
				data, err = beside, nil
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return "", empty, ctx.Err()
			}
			return "", empty, &TypstError{fmt.Sprintf("cannot read %s. Check the file name and the folder", name)}
		}
		return "", typstpkg.Files{Data: map[string][]byte{name: data}, Size: int64(len(data))}, nil
	}
	archive, ok := typstpkg.ArchiveName(request)
	if !ok {
		return "", empty, &TypstError{"use a versioned @preview package"}
	}
	// Do not allow a computed package name to transmit document data.
	if !literalImport(request, source, loaded) {
		return "", empty, &TypstError{"use a literal package name and version"}
	}
	// Check authority before even looking in the shared cache. Bundled
	// archives can be reused by isolated previews, downloaded ones cannot.
	bundled := hasBundledPackage(archive)
	if !bundled {
		*portable = false
	}
	if !bundled && (imports == nil || imports.Package == nil) {
		return "", empty, &TypstError{request + " needs a trusted workspace"}
	}
	load := func(ctx context.Context) (typstpkg.Files, error) {
		var data []byte
		var err error
		if bundled {
			data, err = bundledPackage(ctx, archive)
			if err != nil {
				return empty, &TypstError{"cannot read " + request}
			}
		} else {
			data, err = imports.Package(ctx, request)
			if err != nil {
				if ctx.Err() != nil {
					return empty, ctx.Err()
				}
				return empty, &TypstError{"cannot download " + request + ". Check the version and connection"}
			}
		}
		unit, err := typstpkg.Unpack(ctx, data)
		if err != nil {
			if ctx.Err() != nil {
				return empty, ctx.Err()
			}
			return empty, &TypstError{"cannot unpack " + request}
		}
		return unit, nil
	}
	if s == nil {
		unit, err := load(ctx)
		return request, unit, err
	}
	unit, err := s.packages.Load(ctx, request, load)
	if err != nil {
		s.packages.Forget(request)
	}
	return request, unit, err
}

func literalImport(spec, source string, loaded []typstpkg.Files) bool {
	literal := `"` + spec + `"`
	if strings.Contains(source, literal) {
		return true
	}
	for _, unit := range loaded {
		for name, data := range unit.Data {
			if catalog.PreviewTypst.InputForPath(name) == catalog.InputSource && bytes.Contains(data, []byte(literal)) {
				return true
			}
		}
	}
	return false
}
