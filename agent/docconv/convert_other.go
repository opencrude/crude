//go:build !js

package docconv

import (
	"io"

	"github.com/conductor-oss/markitdown"
)

func convert(r io.ReadSeeker, h hints) (string, error) {
	result, err := markitdown.New().ConvertReader(r, markitdown.StreamInfo{Extension: h.ext, Filename: h.name, LocalPath: h.path, MIMEType: h.mime})
	if err != nil {
		return "", err
	}
	return result.Markdown, nil
}
