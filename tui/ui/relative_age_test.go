package ui

import (
	"testing"
	"time"
)

func TestRelativeAgeIsCompact(t *testing.T) {
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		when time.Time
		want string
	}{
		{time.Time{}, ""},
		{now.Add(time.Minute), "now"},
		{now.Add(-27 * time.Second), "now"},
		{now.Add(-4*time.Minute - 59*time.Second), "4m"},
		{now.Add(-12*time.Hour - 46*time.Minute), "12h"},
		{now.Add(-3 * 24 * time.Hour), "3d"},
		{time.Date(2026, 2, 7, 9, 0, 0, 0, time.UTC), "Feb 7"},
		{time.Date(2025, 2, 7, 9, 0, 0, 0, time.UTC), "Feb 2025"},
	}
	for _, c := range cases {
		if got := RelativeAge(c.when, now); got != c.want {
			t.Errorf("RelativeAge(%v) = %q, want %q", c.when, got, c.want)
		}
	}
}

// The lane age never needs more than its width, and the unit changes only
// after a full one passed.
func TestShortAgeFitsItsLane(t *testing.T) {
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	for _, c := range []struct {
		age  time.Duration
		want string
	}{
		{-time.Hour, "now"}, {59 * time.Second, "now"}, {time.Minute, "1m"}, {59 * time.Minute, "59m"}, {time.Hour, "1h"},
		{23 * time.Hour, "23h"}, {day, "1d"}, {29 * day, "29d"}, {30 * day, "1mo"}, {364 * day, "12mo"}, {365 * day, "1y"}, {40 * 365 * day, "40y"},
	} {
		if got := ShortAge(now.Add(-c.age), now); got != c.want || len(got) > ShortAgeWidth {
			t.Errorf("ShortAge(%v) = %q, want %q", c.age, got, c.want)
		}
	}
	if got := ShortAge(time.Time{}, now); got != "" {
		t.Errorf("no time shows %q", got)
	}
}
