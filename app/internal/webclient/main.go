// Command webclient is the part of Crude that runs in a web browser. The
// crude binary serves it, built for GOOS=js GOARCH=wasm, with the page in
// app/internal/webpage.
//
// It opens an end-to-end device link (core/remotelink) over a WebSocket to
// the core's /terminal endpoint, pairs the browser with the emoji check, and
// carries the shell's terminal stream (internal/termstream). It takes the
// Kitty graphics, size reports and clipboard copies out of the shell's output
// for the page and hands every other byte to the page's terminal emulator.
package main

func main() { run() }
