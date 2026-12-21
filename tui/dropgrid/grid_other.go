//go:build !windows || !cgo

package dropgrid

import "context"

// Point reports no native grid. A terminal may still send OSC 72 coordinates.
func Point(_, _ int) (int, int, bool) { return 0, 0, false }

// Boundary has no native pointer on this terminal.
type Boundary struct{}

// Watch leaves pointer ownership with the terminal.
func (*Boundary) Watch(context.Context, bool) bool { return false }

// Offer is unavailable without native drag support.
func (*Boundary) Offer(context.Context, string) error { return nil }
