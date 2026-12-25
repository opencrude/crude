package pdfdoc

// Limits that keep a hostile file from holding memory or time.
const (
	// MaxPages is the most pages a document may have.
	MaxPages = 200_000
	// PageWindow bounds initial page-tree traversal and subsequent
	// measurement batches. Distant labels still resolve through FindLabel.
	PageWindow = 8
	// maxOutline bounds the outline entries read, and maxOutlineDepth their
	// nesting.
	maxOutline      = 20_000
	maxOutlineDepth = 24
	// MaxBitmapPixels bounds one Render call.
	MaxBitmapPixels = 16 << 20
)

// ErrPassword reports that the document needs a password, or that the one
// given is wrong.
var ErrPassword error = &textError{"the PDF needs a password", "This PDF needs a password."}

// ErrDamaged reports a file that PDFium cannot read as a PDF.
var ErrDamaged error = &textError{"the file is not a PDF or it is damaged", "This file is not a PDF, or it is damaged."}

// Page is one page's size in points (1/72 inch), as it shows: a page that
// the file turns by 90 degrees has its width and height swapped. Label is
// the page's own number, such as "iv", or empty.
type Page struct {
	W, H  float64
	Label string
}

// OutlineItem is one entry of the document's table of contents. Page is
// -1 when the entry goes nowhere in the document. Y is the place on the page
// in points from its top, or -1 for the top of the page.
type OutlineItem struct {
	Title string
	Depth int
	Page  int
	Y     float64
}

// Info describes an open document.
type Info struct {
	Title   string
	Pages   []Page
	Outline []OutlineItem
	// MoreOutline means the view has only the first entries. ReadOutline
	// returns the complete bounded tree without changing this snapshot.
	MoreOutline bool
}

// Box is a rectangle on a page in points, from the page's top left as the
// page shows. A zero Box marks a character without a place, such as a line
// break that PDFium adds between lines.
type Box struct{ X0, Y0, X1, Y1 float64 }

// Empty reports a box without area.
func (b Box) Empty() bool { return b.X1 <= b.X0 || b.Y1 <= b.Y0 }

// Union returns the smallest box around b and o.
func (b Box) Union(o Box) Box {
	if b.Empty() {
		return o
	}
	if o.Empty() {
		return b
	}
	return Box{min(b.X0, o.X0), min(b.Y0, o.Y0), max(b.X1, o.X1), max(b.Y1, o.Y1)}
}

// Contains reports whether the point is in b.
func (b Box) Contains(x, y float64) bool { return x >= b.X0 && x < b.X1 && y >= b.Y0 && y < b.Y1 }

// Link is a part of a page that goes somewhere: a place in the document
// (Page is its index and Y its height from the page's top in points, or -1)
// or a web address (Page is -1 and URL is set).
type Link struct {
	Boxes []Box
	Page  int
	Y     float64
	URL   string
}

// PageText is a page's text in reading order with the box of each rune.
// PDFium puts a line break ("\r\n") between lines. Text and Boxes have the
// same length and never change.
type PageText struct {
	Text  []rune
	Boxes []Box
	Links []Link
}

// ErrClosed is returned by calls on a closed document.
var ErrClosed error = &textError{"the document is closed", "The document is closed."}

// ErrEngine is returned when PDFium cannot start.
var ErrEngine error = &textError{"cannot start the PDF engine", "Crude cannot start its PDF reader."}
