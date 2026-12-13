// Package browsersession is the browser client's connection to a core,
// apart from the page: the device link (core/remotelink) with the emoji
// check, the shell's terminal stream (internal/termstream), and the output
// filter that takes Kitty graphics, size reports and clipboard copies out
// of the stream for the page. It has no browser code, so it builds and is
// tested on every platform; app/internal/webclient binds it to the
// page.
package browsersession
