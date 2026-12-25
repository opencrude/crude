//go:build !js

package pdfdoc

import (
	"context"
	"errors"

	"github.com/klippa-app/go-pdfium/enums"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
)

// Limits of one page's image scan. A page with more objects keeps the
// images found so far.
const (
	maxPageObjects = 1 << 16
	maxPageImages  = 512
	maxFormDepth   = 8
)

// Images returns the boxes of a page's raster images, in points from its
// top left, including images inside form objects. A dark theme keeps
// photographs as they are while it adapts the rest of the page.
func (d *Document) Images(ctx context.Context, page int) ([]Box, error) {
	if page < 0 || page >= len(d.info.Pages) {
		return nil, errors.New("no such page")
	}
	var out []Box
	err := d.with(ctx, func(inst *instance, od *openDoc) error {
		ref := pageRef(od, page)
		m, err := pageMatrix(inst, od.handle, page)
		if err != nil {
			return err
		}
		n, err := inst.api.FPDFPage_CountObjects(&requests.FPDFPage_CountObjects{Page: ref})
		if err != nil {
			return err
		}
		seen := 0
		var walk func(obj references.FPDF_PAGEOBJECT, form matrix, depth int)
		walk = func(obj references.FPDF_PAGEOBJECT, form matrix, depth int) {
			seen++
			if seen > maxPageObjects || len(out) >= maxPageImages || ctx.Err() != nil {
				return
			}
			kind, err := inst.api.FPDFPageObj_GetType(&requests.FPDFPageObj_GetType{PageObject: obj})
			if err != nil {
				return
			}
			switch kind.Type {
			case enums.FPDF_PAGEOBJ_IMAGE:
				b, err := inst.api.FPDFPageObj_GetBounds(&requests.FPDFPageObj_GetBounds{PageObject: obj})
				if err != nil {
					return
				}
				// Bounds inside a form are in the form's space.
				l, bt, r, t := float64(b.Left), float64(b.Bottom), float64(b.Right), float64(b.Top)
				var xs, ys [4]float64
				for i, p := range [4][2]float64{{l, bt}, {r, bt}, {l, t}, {r, t}} {
					xs[i], ys[i] = form.apply(p[0], p[1])
				}
				box := m.box(min(xs[0], xs[1], xs[2], xs[3]), max(ys[0], ys[1], ys[2], ys[3]), max(xs[0], xs[1], xs[2], xs[3]), min(ys[0], ys[1], ys[2], ys[3]))
				if !box.Empty() {
					out = append(out, box)
				}
			case enums.FPDF_PAGEOBJ_FORM:
				if depth >= maxFormDepth {
					return
				}
				own, err := inst.api.FPDFPageObj_GetMatrix(&requests.FPDFPageObj_GetMatrix{PageObject: obj})
				if err != nil {
					return
				}
				f := own.Matrix
				inner := form.then(matrix{float64(f.A), float64(f.B), float64(f.C), float64(f.D), float64(f.E), float64(f.F)})
				count, err := inst.api.FPDFFormObj_CountObjects(&requests.FPDFFormObj_CountObjects{PageObject: obj})
				if err != nil {
					return
				}
				for i := range count.Count {
					child, err := inst.api.FPDFFormObj_GetObject(&requests.FPDFFormObj_GetObject{PageObject: obj, Index: uint64(i)})
					if err != nil {
						continue
					}
					walk(child.PageObject, inner, depth+1)
				}
			}
		}
		identity := matrix{a: 1, d: 1}
		for i := range n.Count {
			obj, err := inst.api.FPDFPage_GetObject(&requests.FPDFPage_GetObject{Page: ref, Index: i})
			if err != nil {
				continue
			}
			walk(obj.PageObject, identity, 0)
		}
		return ctx.Err()
	})
	return out, err
}

// then returns the map that applies inner first, then m: the space of a
// form inside a form.
func (m matrix) then(inner matrix) matrix {
	return matrix{
		a: inner.a*m.a + inner.b*m.c,
		b: inner.a*m.b + inner.b*m.d,
		c: inner.c*m.a + inner.d*m.c,
		d: inner.c*m.b + inner.d*m.d,
		e: inner.e*m.a + inner.f*m.c + m.e,
		f: inner.e*m.b + inner.f*m.d + m.f,
	}
}
