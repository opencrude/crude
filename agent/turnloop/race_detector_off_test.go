//go:build !race

package turnloop

// raceDetector reports a build with the race detector. It slows code several
// times over, so a wall-clock bound in a test must allow more time there.
const raceDetector = false
