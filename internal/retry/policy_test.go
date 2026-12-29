package retry

import (
	"context"
	"errors"
	"math"
	"net/http"
	"testing"
	"testing/synctest"
	"time"
)

func TestCooldownNeverExceedsFiveMinutes(t *testing.T) {
	for _, attempt := range []int{0, 1, 2, 8, 32, 1000, math.MaxInt} {
		for _, base := range []time.Duration{-1, 0, time.Millisecond, time.Second, 24 * time.Hour, math.MaxInt64} {
			for _, ceiling := range []time.Duration{0, time.Millisecond, time.Minute, 24 * time.Hour, math.MaxInt64} {
				delay := Exponential(attempt, base, ceiling)
				if delay < 0 || delay > 5*time.Minute {
					t.Fatalf("attempt=%d base=%s ceiling=%s: %s", attempt, base, ceiling, delay)
				}
				jitter := Jitter(attempt, base, ceiling)
				if jitter < delay*3/4 || jitter > delay {
					t.Fatalf("jitter=%s outside bounded delay=%s", jitter, delay)
				}
			}
		}
	}
}

func TestServerHintsHaveTheSameAbsoluteCeiling(t *testing.T) {
	now := time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, header, value string
		want                time.Duration
	}{
		{"day", "Retry-After", "86400", 5 * time.Minute},
		{"huge", "retry-after-ms", "1e300", 5 * time.Minute},
		{"date", "Retry-After", now.Add(24 * time.Hour).Format(http.TimeFormat), 5 * time.Minute},
		{"past", "Retry-After", now.Add(-time.Hour).Format(http.TimeFormat), time.Second},
		{"fraction", "retry-after-ms", "1250", 1250 * time.Millisecond},
		{"zero", "Retry-After", "0", time.Second},
		{"invalid", "Retry-After", "later", time.Second},
		{"infinity", "Retry-After", "Inf", time.Second},
		{"nan", "Retry-After", "NaN", time.Second},
		{"negative", "Retry-After", "-3", time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := &http.Response{Header: http.Header{}}
			response.Header.Set(tc.header, tc.value)
			if got := ServerDelay(response, time.Second, now); got != tc.want {
				t.Fatalf("delay=%s want=%s", got, tc.want)
			}
		})
	}
}

func TestWaitAlwaysHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, delay := range []time.Duration{0, -time.Second, 24 * time.Hour} {
		if err := Wait(ctx, delay); !errors.Is(err, context.Canceled) {
			t.Fatalf("delay=%s: %v", delay, err)
		}
	}
	ctx, cancel = context.WithCancel(context.Background())
	time.AfterFunc(time.Millisecond, cancel)
	started := time.Now()
	if err := Wait(ctx, 24*time.Hour); !errors.Is(err, context.Canceled) || time.Since(started) > time.Second {
		t.Fatalf("long cooldown is not promptly cancellable: %v", err)
	}
}

func TestInterruptOutranksCooldownExpiryButNotCancellation(t *testing.T) {
	wake := make(chan struct{})
	close(wake)
	for _, delay := range []time.Duration{0, MaxCooldown} {
		if err := WaitInterruptible(t.Context(), delay, nil, wake); !errors.Is(err, ErrInterrupted) {
			t.Fatalf("delay=%s: published wake was lost: %v", delay, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := WaitInterruptible(ctx, 0, wake, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("wake overrode Stop: %v", err)
	}
}

func TestRaceAsksAgainWhileARequestIsSilent(t *testing.T) {
	refused := errors.New("refused")
	for _, c := range []struct {
		name  string
		takes []time.Duration // of each request, 0 for one that gets no answer
		bad   int             // the requests before this one end in an error
		most  int
		after time.Duration
		value int
		err   error
	}{
		{name: "a fast answer needs one request", takes: []time.Duration{time.Second}, most: 3, after: time.Second, value: 1},
		{name: "the second request is faster", takes: []time.Duration{0, time.Second}, most: 3, after: 5 * time.Second, value: 2},
		{name: "a slow first answer still counts", takes: []time.Duration{5 * time.Second, 9 * time.Second}, most: 3, after: 5 * time.Second, value: 1},
		{name: "an error ends it at once", takes: []time.Duration{time.Second}, bad: 1, most: 3, after: time.Second, err: refused},
		{name: "an error leaves the open request", takes: []time.Duration{6 * time.Second, 3 * time.Second}, bad: 1, most: 2, after: 7 * time.Second, value: 2},
		{name: "no answer at all", takes: []time.Duration{0, 0, 0}, most: 3, after: 20 * time.Second, err: context.DeadlineExceeded},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				start, made := time.Now(), 0
				value, err := Race(ctx, 4*time.Second, c.most, func(ctx context.Context) (int, error) {
					made++
					number := made
					if number > len(c.takes) {
						t.Errorf("request %d was not expected", number)
						return 0, refused
					}
					if c.takes[number-1] == 0 {
						<-ctx.Done()
						return 0, ctx.Err()
					}
					if err := Wait(ctx, c.takes[number-1]); err != nil {
						return 0, err
					}
					if number <= c.bad {
						return 0, refused
					}
					return number, nil
				})
				if took := time.Since(start); value != c.value || !errors.Is(err, c.err) || took != c.after {
					t.Errorf("got %d, %v after %s", value, err, took)
				}
			})
		})
	}
}
