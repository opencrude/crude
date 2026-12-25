// Command deviceclient is the whole Crude shell for the browser that shows
// it. The page starts it in a worker, so the interface never holds the
// page's fingers and frames. tools/webbuild builds it for GOOS=js.
package main

func main() { run() }
