// Package sched decides which minutes are special: the 15-minute log slots
// and the daily 08:00 Pushover push. The program has one loop that wakes at
// every whole minute, reads the sensor, and then asks this package whether
// that minute is also a slot or the push time — so the slot write and the
// push always use the reading that was just taken, without a second timer
// racing the minute loop.
//
// Slots are on the UTC grid (epoch multiples of 15 minutes), which is
// identical to :00/:15/:30/:45 on the wall clock for every whole-hour UTC
// offset — and stays aligned across DST transitions, including the repeated
// hour of a fall-back (each wall-clock occurrence is logged with its own
// offset, e.g. 02:15+02:00 and 02:15+01:00).
package sched

import "time"

// IsSlot reports whether the minute t (seconds ignored) is a 15-minute log
// slot (:00/:15/:30/:45).
func IsSlot(t time.Time) bool {
	return t.Truncate(time.Minute).Unix()%(15*60) == 0
}

// IsDaily reports whether the minute t (seconds ignored) is hour:min on the
// wall clock in loc. A minute that does not exist on a DST day never
// matches; 08:00 exists on every day in every zone with DST at night.
func IsDaily(t time.Time, hour, min int, loc *time.Location) bool {
	l := t.In(loc)
	return l.Hour() == hour && l.Minute() == min
}
