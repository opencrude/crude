package textsearch

import "math"

// Index keeps exact source ranges in match order, without retaining the
// source or any captures. The zero value is empty.
type Index struct {
	pages []spanPage
	count int
}

// A dense page uses four bytes per hit. Widen only pages whose endpoints
// are far apart. Growing the page directory never copies previous hits.
const spansPerPage = 256

type spanPage struct {
	base int
	near [][2]uint16
	far  [][2]int
}

// Index records all matches in text for navigation and replacement.
func (m *Matcher) Index(text string) Index {
	var x Index
	for hit := range m.Spans(text) {
		if x.count%spansPerPage == 0 {
			x.pages = append(x.pages, spanPage{base: hit.Start})
		}
		p := &x.pages[len(x.pages)-1]
		if p.far == nil && hit.End-p.base > math.MaxUint16 {
			p.far = make([][2]int, 0, cap(p.near))
			for _, pair := range p.near {
				p.far = append(p.far, [2]int{p.base + int(pair[0]), p.base + int(pair[1])})
			}
			p.near = nil
		}
		if p.far != nil {
			p.far = append(p.far, [2]int{hit.Start, hit.End})
		} else {
			if p.near == nil && x.count != 0 {
				p.near = make([][2]uint16, 0, spansPerPage)
			}
			p.near = append(p.near, [2]uint16{uint16(hit.Start - p.base), uint16(hit.End - p.base)})
		}
		x.count++
	}
	return x
}

// Len returns the number of matches.
func (x Index) Len() int { return x.count }

// At returns match i without capture indices, as in Spans.
func (x Index) At(i int) Match {
	p := &x.pages[i/spansPerPage]
	if p.far != nil {
		pair := p.far[i%spansPerPage]
		return Match{Start: pair[0], End: pair[1]}
	}
	pair := p.near[i%spansPerPage]
	return Match{Start: p.base + int(pair[0]), End: p.base + int(pair[1])}
}
