//go:build !js

package imagepreview

import (
	"bytes"
	"context"
	"image"

	tea "charm.land/bubbletea/v2"
)

// Only a shell in a browser leaves pictures to the browser (browser_js.go).

func browserPicture(context.Context, []byte, tea.ImageProtocol) (Decoded, bool) {
	return Decoded{}, false
}

func browserDecode(context.Context, []byte, string, image.Config) image.Image { return nil }

func browserEncode(*bytes.Buffer, image.Image) bool { return false }
