package tz

import (
	"testing"
	"time"
)

func ms(s string) int64 {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t.UnixMilli()
}

// Node: "gives WITA as +8 h and follows daylight saving where a zone has it".
func TestOffsetsFollowTheZone(t *testing.T) {
	const hour = int64(3_600_000)
	cases := []struct {
		zone string
		at   string
		want int64
	}{
		{"Asia/Makassar", "2026-11-17T02:00:00Z", 8 * hour},
		{"Asia/Jakarta", "2026-11-17T02:00:00Z", 7 * hour},
		{"UTC", "2026-11-17T02:00:00Z", 0},
		{"Europe/Amsterdam", "2026-07-01T12:00:00Z", 2 * hour},
		{"Europe/Amsterdam", "2026-01-01T12:00:00Z", hour},
	}
	for _, c := range cases {
		got, err := OffsetMs(c.zone, ms(c.at))
		if err != nil {
			t.Fatalf("%s: %v", c.zone, err)
		}
		if got != c.want {
			t.Errorf("OffsetMs(%s, %s) = %d, want %d", c.zone, c.at, got, c.want)
		}
	}
	for _, bad := range []string{"", "Local", "Mars/Olympus"} {
		if Valid(bad) {
			t.Errorf("Valid(%q) = true", bad)
		}
	}
}
