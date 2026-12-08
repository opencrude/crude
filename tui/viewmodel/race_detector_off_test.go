//go:build !race

package viewmodel

// raceDetector reports a build with the race detector. It slows code several
// times over, so frame times measured in such a build are not the user's.
const raceDetector = false
