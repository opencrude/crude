//go:build !race

package rendering

// raceDetector reports a build with the race detector. Its instrumentation
// moves values to the heap, so allocations measured in such a build are not
// the user's.
const raceDetector = false
