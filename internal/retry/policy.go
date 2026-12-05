// Package retry owns the cooldown contract for every Crude-managed automatic
// retry. Attempt budgets and replay safety remain with the operation owner.
package retry

import (
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// MaxCooldown is an absolute ceiling, including server hints and settings.
// It limits each wait, not a task's lifetime or a request's attempt budget.
const MaxCooldown = 5 * time.Minute

// Clamp makes a cooldown safe before duration arithmetic or timer creation.
func Clamp(delay time.Duration) time.Duration {
	return max(0, min(delay, MaxCooldown))
}

// Exponential saturates without overflowing, even after a multi-day outage.
// Attempts are one-based. A nonpositive ceiling means the absolute ceiling.
func Exponential(attempt int, base, ceiling time.Duration) time.Duration {
	if ceiling <= 0 {
		ceiling = MaxCooldown
	}
	ceiling = Clamp(ceiling)
	delay := min(Clamp(base), ceiling)
	for remaining := max(0, attempt-1); remaining > 0 && delay > 0 && delay < ceiling; remaining-- {
		if delay >= ceiling/2 {
			return ceiling
		}
		delay *= 2
	}
	return min(delay, ceiling)
}

// Jitter keeps an exponential cooldown within 75–100% of its bounded value.
func Jitter(attempt int, base, ceiling time.Duration) time.Duration {
	delay := Exponential(attempt, base, ceiling)
	spread := delay / 4
	if spread <= 0 {
		return delay
	}
	return delay - spread + time.Duration(rand.Int64N(int64(spread)+1))
}

// ServerDelay accepts Retry-After (seconds or HTTP date) and retry-after-ms.
// Server advice supplies a minimum, but never exceeds the five-minute ceiling.
// A zero/past hint cannot remove the local backoff and create a hot retry loop.
// Invalid/nonfinite hints fall back to the already-bounded local policy.
func ServerDelay(resp *http.Response, fallback time.Duration, now time.Time) time.Duration {
	fallback = Clamp(fallback)
	if advised, ok := AdvisedDelay(resp, now); ok {
		return max(fallback, Clamp(advised))
	}
	return fallback
}

// maxAdvisedDelay bounds a parsed hint so duration arithmetic cannot overflow.
const maxAdvisedDelay = 30 * 24 * time.Hour

// AdvisedDelay is the server's own Retry-After or retry-after-ms hint before
// the cooldown ceiling applies, so callers can tell a short wait from a window
// (a daily quota) that no automatic retry can outlast. ok is false without a
// valid hint.
func AdvisedDelay(resp *http.Response, now time.Time) (time.Duration, bool) {
	if resp == nil {
		return 0, false
	}
	for _, hint := range []struct {
		header string
		unit   time.Duration
	}{
		{"retry-after-ms", time.Millisecond},
		{"Retry-After", time.Second},
	} {
		value := strings.TrimSpace(resp.Header.Get(hint.header))
		if value == "" {
			continue
		}
		if count, err := strconv.ParseFloat(value, 64); err == nil && count >= 0 && !math.IsNaN(count) && !math.IsInf(count, 0) {
			if count >= float64(maxAdvisedDelay)/float64(hint.unit) {
				return maxAdvisedDelay, true
			}
			return time.Duration(count * float64(hint.unit)), true
		}
		if hint.header == "Retry-After" {
			if when, err := http.ParseTime(value); err == nil {
				return max(0, min(when.Sub(now), maxAdvisedDelay)), true
			}
		}
	}
	return 0, false
}

// Wait is cancellation-aware and applies the ceiling again at the timer boundary.
func Wait(ctx context.Context, delay time.Duration) error {
	return WaitInterruptible(ctx, delay, nil, nil)
}

// ErrInterrupted means the owner ended a cooldown without cancelling its work.
var ErrInterrupted = errors.New("retry wait interrupted")

// WaitInterruptible also ends the cooldown when either optional wake channel
// closes. Cancellation and an already-published wake take priority over expiry.
func WaitInterruptible(ctx context.Context, delay time.Duration, wake, other <-chan struct{}) error {
	if err := waitState(ctx, wake, other); err != nil {
		return err
	}
	delay = Clamp(delay)
	if delay == 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-wake:
	case <-other:
	case <-timer.C:
	}
	return waitState(ctx, wake, other)
}

func waitState(ctx context.Context, wake, other <-chan struct{}) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-wake:
		return ErrInterrupted
	case <-other:
		return ErrInterrupted
	default:
		return nil
	}
}
