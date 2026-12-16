package pdfdoc

import (
	"context"
	"encoding/binary"
	"math"
	"reflect"

	"github.com/klippa-app/go-pdfium/references"
	"github.com/tetratelabs/wazero/api"
)

// go-pdfium v1.17.3 sends FPDFBookmark_GetDest to PDFium's
// FPDFBookmark_Find, so it never finds an outline entry's destination, and
// the release that fixes it pulls in a new WebAssembly runtime. Until the
// dependency moves, rawBookmarkPlace calls PDFium's own functions on the
// instance's module. Every step checks what it finds and gives up quietly,
// which leaves the entry without a page, as before.

// raw reaches the WebAssembly module behind an instance.
type raw struct {
	impl   reflect.Value
	ctx    context.Context
	module api.Module
	alloc  interface {
		Malloc(size uint64) (uint64, error)
		Free(pointer uint64) error
	}
}

func rawOf(inst *instance) (r *raw, ok bool) {
	defer func() {
		if recover() != nil {
			r, ok = nil, false
		}
	}()
	impl := inst.api.GetImplementation()
	alloc, ok := impl.(interface {
		Malloc(size uint64) (uint64, error)
		Free(pointer uint64) error
	})
	if !ok {
		return nil, false
	}
	v := reflect.ValueOf(impl)
	if v.Kind() != reflect.Pointer || v.Elem().Kind() != reflect.Struct {
		return nil, false
	}
	v = v.Elem()
	module, ok := reflect.TypeAssert[api.Module](v.FieldByName("Module"))
	if !ok || module == nil {
		return nil, false
	}
	ctx, ok := reflect.TypeAssert[context.Context](v.FieldByName("Context"))
	if !ok || ctx == nil {
		return nil, false
	}
	return &raw{impl: v, ctx: ctx, module: module, alloc: alloc}, true
}

// handle returns PDFium's pointer for a reference from one of the
// implementation's lookup tables.
func (r *raw) handle(table string, key any) (h uint64, ok bool) {
	defer func() {
		if recover() != nil {
			h, ok = 0, false
		}
	}()
	m := r.impl.FieldByName(table)
	if m.Kind() != reflect.Map {
		return 0, false
	}
	entry := m.MapIndex(reflect.ValueOf(key))
	if !entry.IsValid() || entry.IsNil() {
		return 0, false
	}
	p := entry.Elem().FieldByName("handle")
	if p.Kind() != reflect.Pointer || p.IsNil() {
		return 0, false
	}
	return p.Elem().Uint(), true
}

func (r *raw) call(name string, args ...uint64) (uint64, bool) {
	fn := r.module.ExportedFunction(name)
	if fn == nil {
		return 0, false
	}
	res, err := fn.Call(r.ctx, args...)
	if err != nil || len(res) == 0 {
		return 0, false
	}
	return res[0], true
}

// rawBookmarkPlace returns the page index of an outline entry's own
// destination and its location in page coordinates. found is false when
// the entry has no destination of its own.
func rawBookmarkPlace(inst *instance, doc references.FPDF_DOCUMENT, b references.FPDF_BOOKMARK) (page int, x, y float64, hasY, found bool) {
	r, ok := rawOf(inst)
	if !ok {
		return 0, 0, 0, false, false
	}
	docH, ok := r.handle("documentRefs", doc)
	if !ok {
		return 0, 0, 0, false, false
	}
	bmH, ok := r.handle("bookmarkRefs", b)
	if !ok {
		return 0, 0, 0, false, false
	}
	dest, ok := r.call("FPDFBookmark_GetDest", docH, bmH)
	if !ok || dest == 0 {
		return 0, 0, 0, false, false
	}
	index, ok := r.call("FPDFDest_GetDestPageIndex", docH, dest)
	if !ok {
		return 0, 0, 0, false, false
	}
	page = int(int32(uint32(index)))
	// Three ints (has x, has y, has zoom) then three floats (x, y, zoom).
	mem, err := r.alloc.Malloc(24)
	if err != nil || mem == 0 {
		return page, 0, 0, false, true
	}
	defer func() { _ = r.alloc.Free(mem) }()
	if ok, _ := r.call("FPDFDest_GetLocationInPage", dest, mem, mem+4, mem+8, mem+12, mem+16, mem+20); ok == 0 {
		return page, 0, 0, false, true
	}
	buf, okRead := r.module.Memory().Read(uint32(mem), 24)
	if !okRead {
		return page, 0, 0, false, true
	}
	if binary.LittleEndian.Uint32(buf[0:]) != 0 {
		x = float64(math.Float32frombits(binary.LittleEndian.Uint32(buf[12:])))
	}
	if binary.LittleEndian.Uint32(buf[4:]) != 0 {
		y = float64(math.Float32frombits(binary.LittleEndian.Uint32(buf[16:])))
		hasY = true
	}
	return page, x, y, hasY, true
}
