package metrics

// goroutineID is unknown in a browser: a stack trace, the only way to read
// it, costs more there than a whole scroll step. Blocking records nothing.
func goroutineID() uint64 { return 0 }
