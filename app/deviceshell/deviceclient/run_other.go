//go:build !js

package main

import (
	"fmt"
	"os"
)

// run explains where the program runs. Only a browser can host it.
func run() {
	fmt.Fprintln(os.Stderr, "deviceclient runs in a web browser; build it with go run ./tools/webbuild")
	os.Exit(2)
}
