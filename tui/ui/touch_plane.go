package ui

// touch_plane.go is content that a viewer moves and scales by itself. Two
// fingers then hold the page they touch: nothing waits for a frame, and the
// component only prepares pictures and takes the place where the fingers let
// go.

// TouchPlane is a drawing as pictures on a plane. All lengths are cells.
type TouchPlane struct {
	// Owner names the open document, and Layout one layout of it. A new scale
	// is a new layout.
	Owner, Layout string
	// Scale is the size now, Min and Max bound it, and Fit is as wide as the
	// view.
	Scale, Min, Max, Fit float64
	// X and Y are the place at the top left of the view, W and H all content.
	X, Y, W, H float64
	// PictureW and PictureH are the size of a single picture without the
	// margins around it, and Actual the scale of its real size, or zero.
	PictureW, PictureH, Actual float64
	// Free content has no edges, and one finger does something else with it.
	Free bool
	// Ready says that the screen shows this place with all its pictures.
	Ready    bool
	Pictures []PlanePicture
	// Pages are the pages near the view. The space between two pages does not
	// grow with them, so only pages say where a place is in another layout.
	Pages []PlanePage
}

// PlanePage is a page and the rows that it takes.
type PlanePage struct {
	Page int
	Y, H float64
}

// PlanePicture is a picture that the viewer has, and where it lies. A later one
// is above an earlier one.
type PlanePicture struct {
	Image      uint32
	X, Y, W, H float64
	// Soft is a small picture that stands in for the ones above it. The view is
	// complete without it.
	Soft bool
}

// TouchPlaner is a TouchSurface that a viewer can move by itself.
type TouchPlaner interface {
	TouchSurface
	// TouchPlane describes the content now. It is false while the viewer
	// cannot draw it, for example without pictures.
	TouchPlane() (TouchPlane, bool)
	// TouchLook prepares what TouchPinch with the same values would show, and
	// moves nothing.
	TouchLook(factor, x, y, columns, rows float64)
	// TouchSettled ends a zoom. A size that is almost the width of the view
	// becomes it.
	TouchSettled() bool
}
