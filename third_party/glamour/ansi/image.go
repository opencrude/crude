package ansi

import (
	"io"
	"strings"
)

// An ImageElement is used to render images elements.
type ImageElement struct {
	Text     string
	BaseURL  string
	URL      string
	Child    ElementRenderer
	TextOnly bool
}

func embeddedImage(target string) bool {
	return len(target) >= 5 && strings.EqualFold(target[:5], "data:")
}

// Render renders an ImageElement.
func (e *ImageElement) Render(w io.Writer, ctx RenderContext) error {
	// An image embedded in the document (a data: URI) has no address to
	// show or follow: its payload is not text for a reader.
	embedded := embeddedImage(e.URL)
	textOnly := e.TextOnly || embedded

	// Make OSC 8 hyperlink token.
	hyperlink, resetHyperlink := "", ""
	// A table footer moves the printed address, not the caption's link.
	if !embedded {
		hyperlink, resetHyperlink, _ = makeHyperlink(e.URL)
	}

	style := ctx.options.Styles.ImageText
	if textOnly {
		style.Format = strings.TrimSuffix(style.Format, " →")
	}

	if len(e.Text) > 0 {
		token := hyperlink + e.Text + resetHyperlink
		el := &BaseElement{
			Token: token,
			Style: style,
		}
		err := el.Render(w, ctx)
		if err != nil {
			return err
		}
	}

	if textOnly {
		return nil
	}

	if len(e.URL) > 0 {
		href, prefix := resolveRelativeURL(e.BaseURL, e.URL), " "
		if label := ctx.options.LinkLabel; label != nil {
			decoration, text := label(href)
			prefix, href = prefix+decoration, text
		}
		token := hyperlink + href + resetHyperlink
		el := &BaseElement{
			Token:  token,
			Prefix: prefix,
			Style:  ctx.options.Styles.Image,
		}
		err := el.Render(w, ctx)
		if err != nil {
			return err
		}
	}

	return nil
}
