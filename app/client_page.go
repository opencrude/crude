package app

import (
	"crude/app/internal/webpage"
	"crude/tui/imagepreview"
)

// clientPage is the browser client. The shell that runs on a device fetches
// the renderers for its pictures from it.
var clientPage = webpage.New(func() []webpage.File {
	var files []webpage.File
	for _, file := range imagepreview.RendererFiles() {
		files = append(files, webpage.File(file))
	}
	return files
})
