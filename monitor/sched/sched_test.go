package sched

import (
	"testing"
	"time"
	_ "time/tzdata" // Europe/Vienna must resolve in tests
)

func vienna(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Vienna")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func mustParse(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestIsSlot(t *testing.T) {
	cases := map[string]bool{
		"2026-12-07T14:15:00Z": true,
		"2026-12-07T14:15:59Z": true, // seconds ignored
		"2026-12-07T14:00:00Z": true,
		"2026-12-07T14:14:00Z": false,
		"2026-12-07T14:16:00Z": false,
		"2026-12-07T14:45:00Z": true,
	}
	for in, want := range cases {
		if got := IsSlot(mustParse(t, in)); got != want {
			t.Errorf("IsSlot(%s) = %v, want %v", in, got, want)
		}
	}
}

// Every slot is on :00/:15/:30/:45 of the Vienna wall clock, in winter and
// summer, and there are exactly 4 slots per real hour.
func TestSlotsAlignWithLocalClock(t *testing.T) {
	loc := vienna(t)
	for _, s := range []string{"2026-12-07T13:00:00Z", "2026-07-07T11:00:00Z"} {
		base := mustParse(t, s)
		n := 0
		for i := 0; i < 60; i++ {
			m := base.Add(time.Duration(i) * time.Minute)
			if IsSlot(m) {
				n++
				if l := m.In(loc); l.Minute()%15 != 0 {
					t.Fatalf("slot %s is not aligned locally", l)
				}
			}
		}
		if n != 4 {
			t.Fatalf("%d slots in one hour, want 4", n)
		}
	}
}

// Across the fall-back transition (2026-10-25, 03:00+02:00 → 02:00+01:00)
// both wall-clock 02:15s are slots — the log keeps them apart by offset.
func TestSlotsAcrossDSTFallBack(t *testing.T) {
	loc := vienna(t)
	var got []string
	for m := mustParse(t, "2026-10-25T00:00:00Z"); m.Before(mustParse(t, "2026-10-25T02:01:00Z")); m = m.Add(time.Minute) {
		if IsSlot(m) {
			got = append(got, m.In(loc).Format("15:04-07:00"))
		}
	}
	want := []string{
		"02:00+02:00", "02:15+02:00", "02:30+02:00", "02:45+02:00",
		"02:00+01:00", "02:15+01:00", "02:30+01:00", "02:45+01:00",
		"03:00+01:00",
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("slot %d = %s, want %s", i, got[i], want[i])
		}
	}
}

func TestIsDaily(t *testing.T) {
	loc := vienna(t)
	if !IsDaily(time.Date(2026, 12, 7, 8, 0, 30, 0, loc), 8, 0, loc) {
		t.Error("08:00:30 local must match")
	}
	if IsDaily(time.Date(2026, 12, 7, 8, 1, 0, 0, loc), 8, 0, loc) {
		t.Error("08:01 must not match")
	}
	if IsDaily(mustParse(t, "2026-12-07T08:00:00Z"), 8, 0, loc) {
		t.Error("08:00 UTC is 09:00 in Vienna in winter")
	}
	// DST days: 08:00 local is 06:00 UTC after spring-forward and 07:00 UTC
	// after fall-back.
	if !IsDaily(mustParse(t, "2026-03-29T06:00:00Z"), 8, 0, loc) {
		t.Error("spring-forward day: 06:00 UTC must be 08:00 local")
	}
	if !IsDaily(mustParse(t, "2026-10-25T07:00:00Z"), 8, 0, loc) {
		t.Error("fall-back day: 07:00 UTC must be 08:00 local")
	}
	// exactly once per day
	n := 0
	for m := mustParse(t, "2026-10-24T22:00:00Z"); m.Before(mustParse(t, "2026-10-25T23:00:00Z")); m = m.Add(time.Minute) {
		if IsDaily(m, 8, 0, loc) {
			n++
		}
	}
	if n != 1 {
		t.Errorf("08:00 matched %d times on the fall-back day, want 1", n)
	}
}
