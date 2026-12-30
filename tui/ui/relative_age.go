package ui

import (
	"fmt"
	"strconv"
	"time"
)

// RelativeAge is the one compact age format for lists: "now", "4m", "12h",
// "3d", then a date. Rows that repeat an age column stay short and aligned;
// detail views show the exact timestamp instead.
func RelativeAge(when, now time.Time) string {
	if when.IsZero() {
		return ""
	}
	elapsed := max(now.Sub(when), 0)
	switch {
	case elapsed < time.Minute:
		return "now"
	case elapsed < time.Hour:
		return fmt.Sprintf("%dm", int(elapsed.Minutes()))
	case elapsed < 24*time.Hour:
		return fmt.Sprintf("%dh", int(elapsed.Hours()))
	case elapsed < 30*24*time.Hour:
		return fmt.Sprintf("%dd", int(elapsed.Hours()/24))
	case when.Year() == now.Year():
		return when.Format("Jan 2")
	default:
		return when.Format("Jan 2006")
	}
}

// ShortAgeWidth holds every age of the last hundred years.
const ShortAgeWidth = 4

// ShortAge is the age for a lane beside other content, where a date would
// take the room of that content: "now", "4m", "12h", "3d", "7mo", "2y". Give
// the exact time where the person asks for it, for example in a tooltip.
func ShortAge(when, now time.Time) string {
	if when.IsZero() {
		return ""
	}
	elapsed := max(now.Sub(when), 0)
	days := int(elapsed.Hours() / 24)
	switch {
	case elapsed < time.Minute:
		return "now"
	case elapsed < time.Hour:
		return strconv.Itoa(int(elapsed.Minutes())) + "m"
	case days < 1:
		return strconv.Itoa(int(elapsed.Hours())) + "h"
	case days < 30:
		return strconv.Itoa(days) + "d"
	case days < 365:
		return strconv.Itoa(days/30) + "mo"
	}
	return strconv.Itoa(days/365) + "y"
}
