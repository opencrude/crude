//go:build !race

package sessionimport

// raceDetector reports a build with the race detector. It makes a read about
// ten times slower, so a time measured in such a build is not the user's.
const raceDetector = false
