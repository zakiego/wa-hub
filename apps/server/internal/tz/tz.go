// Package tz gives the zone offsets for an account's policy (ADR 0005). Days,
// business hours and quiet hours are local to the account. vorneo's zone,
// Asia/Makassar (WITA), has no daylight saving, so its offset is a constant; a
// zone that has it gets the offset in force at the moment asked.
package tz

import (
	"fmt"
	"sync"
	"time"
)

var locations sync.Map // zone name to *time.Location

func load(zone string) (*time.Location, error) {
	if v, ok := locations.Load(zone); ok {
		return v.(*time.Location), nil
	}
	// time.LoadLocation reads "" as UTC and "Local" as the host zone. Neither
	// is an IANA name, and Intl refuses both.
	if zone == "" || zone == "Local" {
		return nil, fmt.Errorf("unknown time zone %q", zone)
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return nil, err
	}
	locations.Store(zone, loc)
	return loc, nil
}

// Valid reports whether zone is an IANA zone name this binary knows.
func Valid(zone string) bool {
	_, err := load(zone)
	return err == nil
}

// OffsetMs is the milliseconds to add to the UTC moment t (epoch ms) to get
// the wall clock in zone at that moment.
func OffsetMs(zone string, t int64) (int64, error) {
	loc, err := load(zone)
	if err != nil {
		return 0, err
	}
	_, off := time.UnixMilli(t).In(loc).Zone()
	return int64(off) * 1000, nil
}
