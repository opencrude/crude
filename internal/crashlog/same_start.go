package crashlog

import "time"

// sameStart allows the time between process creation and the report header,
// which startup writes within its first seconds.
func sameStart(processStart, reportStart time.Time) bool {
	gap := reportStart.Sub(processStart)
	return gap > -5*time.Second && gap < 2*time.Minute
}
