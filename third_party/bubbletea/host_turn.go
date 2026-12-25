//go:build !js

package tea

// giveHostTurn is for a browser, where Go shares one thread with the page.
func giveHostTurn() {}
