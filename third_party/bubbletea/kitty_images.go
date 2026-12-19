package tea

import (
	"encoding/base64"
	"slices"
	"strconv"
	"weak"

	"github.com/charmbracelet/x/ansi"
)

// All methods below run only at the single terminal writer, with mu held.
// Reconciliation does not mutate kittyImages until the entire write succeeds.
func (s *cursedRenderer) kittySequence(seq string) {
	if s.kittyTmux {
		seq = ansi.TmuxPassthrough(seq)
	}
	_, _ = s.scr.WriteString(seq)
}

func (s *cursedRenderer) deleteKittyImage(id uint32) {
	s.kittySequence("\x1b_Ga=d,d=I,i=" + strconv.FormatUint(uint64(id), 10) + ",q=2\x1b\\")
}

func (s *cursedRenderer) deleteKittyImages() {
	for _, h := range s.kittyHidden {
		s.deleteKittyImage(h.id)
	}
	for id := range s.kittyImages {
		s.deleteKittyImage(id)
	}
	for _, p := range s.kittyUncertain {
		s.deleteKittyImage(p.Image.id)
	}
}

func (s *cursedRenderer) uploadKittyImage(image *TerminalImage) {
	// Encode a single 3072-byte input chunk into at most 4096 base64 bytes.
	// Never allocate a maximum-image-sized staging buffer, or encode on Update.
	var encoded [4096]byte
	for offset := 0; offset < len(image.png); {
		end := min(offset+3072, len(image.png))
		n := base64.StdEncoding.EncodedLen(end - offset)
		base64.StdEncoding.Encode(encoded[:n], []byte(image.png[offset:end]))
		opts := "m=0"
		if end < len(image.png) {
			opts = "m=1"
		}
		if offset == 0 {
			opts = "a=t,f=100,q=2,i=" + strconv.FormatUint(uint64(image.id), 10) + "," + opts
		} else {
			opts += ",q=2"
		}
		s.kittySequence(ansi.KittyGraphics(encoded[:n], opts))
		offset = end
	}
}

// firstKittyPlacement avoids a transient map on warm frames. Image sets are
// small; no-image and unchanged frames allocate no reconciliation state.
func firstKittyPlacement(placements []ImagePlacement, index int) bool {
	p := placements[index]
	if p.Protocol != ImageKitty || !p.valid() {
		return false
	}
	for _, earlier := range placements[:index] {
		if earlier.Protocol == ImageKitty && earlier.valid() && earlier.Image.id == p.Image.id {
			return false
		}
	}
	return true
}

// A virtual Kitty placement paints nothing without its placeholder cells.
// Keep a small, bounded set of recent uploads on the terminal, not a second
// copy of their pixels in the shell. Only commit the set after writer ack.
const hiddenKittyBytes = 24 << 20
const hiddenKittyCount = 96

type hiddenUpload struct {
	id    uint32
	bytes int
	image weak.Pointer[TerminalImage]
}

func (s *cursedRenderer) planHidden(placements []ImagePlacement) {
	next := s.kittyNextHidden[:0]
	cost := 0
	for _, h := range s.kittyHidden {
		if visibleKitty(placements, h.id) {
			continue
		}
		if h.image.Value() == nil {
			s.deleteKittyImage(h.id)
			continue
		}
		next = append(next, h)
		cost += h.bytes
	}
	for id, p := range s.kittyImages {
		if visibleKitty(placements, id) {
			continue
		}
		n := len(p.Image.png)
		if p.Image.pixels != nil {
			r := p.Image.pixels.Bounds()
			n = max(n, 4*r.Dx()*r.Dy())
		}
		if !p.KeepUpload || n > hiddenKittyBytes {
			s.deleteKittyImage(id)
			continue
		}
		next = append(next, hiddenUpload{id, n, weak.Make(p.Image)})
		cost += n
	}
	drop := 0
	for len(next)-drop > hiddenKittyCount || cost > hiddenKittyBytes {
		h := next[drop]
		s.deleteKittyImage(h.id)
		cost -= h.bytes
		drop++
	}
	s.kittyNextHidden = slices.Delete(next, 0, drop)
}
func visibleKitty(placements []ImagePlacement, id uint32) bool {
	for _, p := range placements {
		if p.Protocol == ImageKitty && p.valid() && p.Image.id == id {
			return true
		}
	}
	return false
}
func (s *cursedRenderer) hasHidden(im *TerminalImage) bool {
	for _, h := range s.kittyHidden {
		if h.id == im.id && h.image.Value() == im {
			return true
		}
	}
	return false
}

func (s *cursedRenderer) reconcileKittyImages(placements []ImagePlacement, invalid, deleted bool) {
	if !invalid && s.lastView != nil && imagePlacementsEqual(placements, s.lastView.Images) && (len(s.kittyImages) > 0 || len(placements) == 0) {
		return
	}
	s.kittyStaged = true
	if invalid {
		s.kittyNextHidden = s.kittyNextHidden[:0]
		if !deleted {
			s.deleteKittyImages()
		}
	} else {
		s.planHidden(placements)
	}
	for i, p := range placements {
		if !firstKittyPlacement(placements, i) {
			continue
		}
		old, uploaded := s.kittyImages[p.Image.id]
		if invalid || !uploaded && !s.hasHidden(p.Image) {
			s.uploadKittyImage(p.Image)
		}
		if invalid || !uploaded || old != p {
			if !invalid && len(s.kittyImages) == 0 {
				s.kittyReveal = true
			}
			// A nonzero stable placement ID replaces geometry instead of adding
			// ambiguous virtual prototypes. Placeholder underline zero selects
			// this sole placement; no additional public descriptor is needed.
			opts := "\x1b_Ga=p,U=1,i=" + strconv.FormatUint(uint64(p.Image.id), 10) +
				",c=" + strconv.Itoa(p.Columns) + ",r=" + strconv.Itoa(p.Rows)
			if p.hasSourceRect() {
				opts += ",x=" + strconv.Itoa(p.SourceX) + ",y=" + strconv.Itoa(p.SourceY) +
					",w=" + strconv.Itoa(p.SourceWidth) + ",h=" + strconv.Itoa(p.SourceHeight)
			}
			s.kittySequence(opts + ",q=2,p=1\x1b\\")
		}
	}
}

func (s *cursedRenderer) commitKittyImages(placements []ImagePlacement) {
	if !s.kittyStaged {
		return
	}
	s.kittyStaged = false
	s.kittyHidden, s.kittyNextHidden = s.kittyNextHidden, s.kittyHidden[:0]
	if len(placements) == 0 && len(s.kittyImages) == 0 {
		s.kittyUncertain = nil
		s.kittyInvalid = false
		return
	}
	if s.kittyImages == nil {
		s.kittyImages = make(map[uint32]ImagePlacement, len(placements))
	} else {
		clear(s.kittyImages)
	}
	for i, p := range placements {
		if firstKittyPlacement(placements, i) {
			s.kittyImages[p.Image.id] = p
		}
	}
	s.kittyUncertain = nil
	s.kittyInvalid = false
}

func (s *cursedRenderer) failKittyImages(placements []ImagePlacement) {
	// A short/failed write may have transmitted some new resources. Retain their
	// exact IDs for deletion on retry/close, without claiming a successful flush.
	for i, p := range placements {
		if firstKittyPlacement(placements, i) {
			if _, owned := s.kittyImages[p.Image.id]; !owned {
				found := false
				for _, uncertain := range s.kittyUncertain {
					if uncertain.Image.id == p.Image.id {
						found = true
						break
					}
				}
				if !found {
					s.kittyUncertain = append(s.kittyUncertain, p)
				}
			}
		}
	}
	s.kittyInvalid = true
}
