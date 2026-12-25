package rendering

import (
	"testing"
	"time"
)

func TestFormatThinkingDuration(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, ""},
		{-time.Second, ""},
		{1500 * time.Millisecond, "1s"},
		{42 * time.Second, "42s"},
		{130 * time.Second, "2m 10s"},
		{3785 * time.Second, "1h 03m 05s"},
	}
	for _, c := range cases {
		if got := FormatThinkingDuration(c.d); got != c.want {
			t.Fatalf("FormatThinkingDuration(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

func TestFormatDurationAvoidsZeroSecondLabel(t *testing.T) {
	if got := FormatDuration(40 * time.Millisecond); got != "<0.1s" {
		t.Fatalf("FormatDuration(40ms) = %q", got)
	}
}

func TestFormatTimeLabelUsesViewerZoneAcrossWireAndHydration(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("viewer", -5*60*60)
	t.Cleanup(func() { time.Local = old })
	instant := time.Date(2001, 2, 3, 1, 20, 0, 0, time.UTC)
	for _, source := range []time.Time{instant, instant.Local(), instant.In(time.FixedZone("remote", 9*60*60))} {
		if got := FormatTimeLabel(source); got != "02/02 20:20" {
			t.Fatalf("source zone=%s label=%q", source.Location(), got)
		}
	}
}

func TestFormatBytes(t *testing.T) {
	for _, test := range []struct {
		bytes int64
		want  string
	}{
		{0, "0 B"},
		{999, "999 B"},
		{1024, "1 KB"},
		{1536, "1.5 KB"},
		{10 * 1024, "10 KB"},
		{1024 * 1024, "1 MB"},
		{3 * 1024 * 1024 / 2, "1.5 MB"},
	} {
		if got := FormatBytes(test.bytes); got != test.want {
			t.Fatalf("FormatBytes(%d) = %q, want %q", test.bytes, got, test.want)
		}
	}
}

func TestPascalCaseToolDoesNotFormatStructuredPayload(t *testing.T) {
	if got := PascalCaseTool(`{"private_id":"agent-8f21"}`); got != "Tool" {
		t.Fatalf("tool name exposed structured payload: %q", got)
	}
}

func TestFormatWindowReadsAsPeopleWriteIt(t *testing.T) {
	for n, want := range map[int]string{200000: "200K", 1000000: "1M", 1048576: "1M", 2097152: "2M", 1050000: "1.05M", 65536: "64K", 384000: "384K", 8192: "8K", 1500000: "1.5M", 500: "500"} {
		if got := FormatWindow(n); got != want {
			t.Errorf("%d reads %q, want %q", n, got, want)
		}
	}
	for n, want := range map[int]string{999: "999", 1000: "1K", 1540: "1.5K", 1048576: "1M", 2300000: "2.3M"} {
		if got := FormatCount(n); got != want {
			t.Errorf("%d counts as %q, want %q", n, got, want)
		}
	}
}
