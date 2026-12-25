package imagepreview

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"math"

	"crude/tui/recolor"
)

// typstPaper adapts a Typst part, which is drawn as black ink on paper, to a
// dark page. Plots and other drawings in it adapt with the page. A photograph
// keeps its colors, so the filter leaves out the pixels that show one.
type typstPaper struct {
	filter *recolor.Filter
	// light and dark are the part with a white and a black area in place of
	// each photograph. Where they differ, a photograph shows. This includes
	// clipping, rotation and anything that is drawn over it. Both are nil
	// for a part without photographs.
	light, dark []byte
}

const typstImage, typstImageData = `"data:image/`, ";base64,"

// newTypstPaper finds the photographs in a drawn part. It returns the part
// to draw, in which a subject on white paper already has adapted paper. width
// is the widest that a picture can show, in pixels.
func newTypstPaper(ctx context.Context, svg []byte, options FitOptions, width int) (*typstPaper, []byte, error) {
	p := &typstPaper{filter: options.Page.Filter()}
	var full, light, dark bytes.Buffer
	photos := false
	for rest := svg; ; {
		at := bytes.Index(rest, []byte(typstImage))
		end := -1
		if at >= 0 {
			at++
			end = bytes.IndexByte(rest[at:], '"')
		}
		if end < 0 {
			for _, b := range []*bytes.Buffer{&full, &light, &dark} {
				b.Write(rest)
			}
			break
		}
		url := rest[at : at+end]
		shown, photo := p.picture(ctx, url, options, width)
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		for _, b := range []*bytes.Buffer{&full, &light, &dark} {
			b.Write(rest[:at])
		}
		full.Write(shown)
		if photo {
			photos = true
			light.Write(plainPicture(color.White))
			dark.Write(plainPicture(color.Black))
		} else {
			light.Write(url)
			dark.Write(url)
		}
		rest = rest[at+end:]
	}
	if photos {
		p.light, p.dark = light.Bytes(), dark.Bytes()
	}
	return p, full.Bytes(), nil
}

// picture returns the picture to show for an embedded one, and whether the
// page filter leaves it out. A picture that cannot be read adapts as part
// of the page.
func (p *typstPaper) picture(ctx context.Context, url []byte, options FitOptions, width int) ([]byte, bool) {
	_, encoded, ok := bytes.Cut(url, []byte(typstImageData))
	if !ok {
		return url, false
	}
	data, err := base64.StdEncoding.DecodeString(string(encoded))
	if err != nil {
		return url, false
	}
	var source image.Image
	vector := isSVG(data)
	if vector {
		doc, err := readSVG(ctx, data, false, nil, true, typstSVGLimits)
		if err != nil {
			return url, false
		}
		defer doc.close()
		scale := min(float64(width)/doc.width, maxCanvas/doc.height)
		canvas := image.NewNRGBA(image.Rect(0, 0, max(1, int(math.Round(doc.width*scale))), max(1, int(math.Round(doc.height*scale)))))
		if err := doc.draw(canvas, canvas.Rect.Dx(), canvas.Rect.Dy()); err != nil {
			return url, false
		}
		source = canvas
	} else if source, err = options.Sources.photo(ctx, data); err != nil {
		return url, false
	}
	from := source.Bounds()
	switch recolor.Analyze(source, from).Treatment(vector) {
	case recolor.Adapt:
		return url, false
	case recolor.Backdrop:
		scale := min(1, float64(width)/float64(from.Dx()))
		canvas := image.NewNRGBA(image.Rect(0, 0, max(1, int(math.Round(float64(from.Dx())*scale))), max(1, int(math.Round(float64(from.Dy())*scale)))))
		if scale == 1 {
			draw.Draw(canvas, canvas.Rect, source, from.Min, draw.Src)
		} else {
			scaleRaster(ctx, canvas, canvas.Rect, source)
		}
		p.filter.BackdropNRGBA(canvas, canvas.Rect)
		if adapted := embeddedPNG(canvas); adapted != nil {
			return adapted, true
		}
	}
	return url, true
}

func plainPicture(c color.Color) []byte {
	pixel := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	pixel.Set(0, 0, c)
	return embeddedPNG(pixel)
}

// embeddedPNG is the picture as the value of an SVG link, or nil.
func embeddedPNG(picture *image.NRGBA) []byte {
	var data bytes.Buffer
	if encodePicture(&data, picture) != nil {
		return nil
	}
	return base64.StdEncoding.AppendEncode([]byte(typstImage[1:]+"png"+typstImageData), data.Bytes())
}

// adapt adapts canvas, on which the part is drawn w by h pixels.
func (p *typstPaper) adapt(ctx context.Context, canvas *image.NRGBA, w, h int) error {
	if p.light == nil {
		p.filter.NRGBA(canvas, canvas.Rect)
		return nil
	}
	var areas [2]*image.NRGBA
	for i, svg := range [][]byte{p.light, p.dark} {
		doc, err := readSVG(ctx, svg, false, color.Black, true, typstSVGLimits)
		if err != nil {
			return err
		}
		areas[i] = image.NewNRGBA(canvas.Rect)
		err = doc.draw(areas[i], w, h)
		doc.close()
		if err != nil {
			return err
		}
	}
	original := bytes.Clone(canvas.Pix)
	p.filter.NRGBA(canvas, canvas.Rect)
	light, dark := areas[0].Pix, areas[1].Pix
	for i := 0; i < len(original); i += 4 {
		photo := int(light[i]) - int(dark[i])
		if photo <= 0 {
			continue
		}
		for j := i; j < i+3; j++ {
			canvas.Pix[j] = uint8((int(original[j])*photo + int(canvas.Pix[j])*(255-photo)) / 255)
		}
	}
	return ctx.Err()
}
