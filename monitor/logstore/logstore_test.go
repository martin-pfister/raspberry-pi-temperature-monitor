package logstore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // Europe/Vienna must resolve in tests
)

const vienna = "Europe/Vienna"

func viennaLoc(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(vienna)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// fixClock pins the store's clock, so tests with fixed dates keep passing
// after those dates are more than a window in the past.
func fixClock(t *testing.T, at time.Time) {
	t.Helper()
	orig := now
	now = func() time.Time { return at }
	t.Cleanup(func() { now = orig })
}

func TestParseLineNewFormat(t *testing.T) {
	loc := viennaLoc(t)
	e, err := ParseLine("2026-12-07 14:15+01:00 21.37", loc)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 7, 14, 15, 0, 0, loc)
	if !e.Time.Equal(want) {
		t.Fatalf("time = %v, want %v", e.Time, want)
	}
	if e.TempC != 21.37 {
		t.Fatalf("temp = %v", e.TempC)
	}
	// the same instant in a different offset
	e, err = ParseLine("2026-12-07 14:15+02:00 21.37", loc)
	if err != nil {
		t.Fatal(err)
	}
	if e.Time.UTC().Hour() != 12 {
		t.Fatalf("offset ignored: %v", e.Time)
	}
}

func TestParseLineOldFormatIsLocal(t *testing.T) {
	loc := viennaLoc(t)
	e, err := ParseLine("2026-12-07 14:15 22.66", loc)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 7, 14, 15, 0, 0, loc)
	if !e.Time.Equal(want) {
		t.Fatalf("time = %v, want %v", e.Time, want)
	}
}

func TestParseLineMalformed(t *testing.T) {
	loc := viennaLoc(t)
	bad := []string{
		"",
		"   ",
		"hello world",
		"2026-12-07 99:99 21.0",
		"2026-13-07 14:15 21.0",
		"2026-12-07 14:15 abc",
		"2026-12-07 14:15 nan",
		"2026-12-07 14:15 1e400",
		"2026-12-07 21.0",
		"2026-12-07 14:15 999",
		"junk 2026-12-07 14:15 21.0",
	}
	for _, line := range bad {
		if _, err := ParseLine(line, loc); err == nil {
			t.Errorf("ParseLine(%q) unexpectedly succeeded", line)
		}
	}
}

// DST: the repeated hour of a fall-back — two entries with the same wall
// clock but different offsets parse to distinct instants.
func TestParseLineDSTFallBack(t *testing.T) {
	loc := viennaLoc(t)
	summer, err := ParseLine("2026-10-25 02:15+02:00 21.00", loc)
	if err != nil {
		t.Fatal(err)
	}
	winter, err := ParseLine("2026-10-25 02:15+01:00 21.00", loc)
	if err != nil {
		t.Fatal(err)
	}
	if !summer.Time.Before(winter.Time) {
		t.Fatalf("summer %v should be before winter %v", summer.Time, winter.Time)
	}
	if winter.Time.Sub(summer.Time) != time.Hour {
		t.Fatalf("gap = %v, want 1h", winter.Time.Sub(summer.Time))
	}
}

func TestFormatLine(t *testing.T) {
	loc := viennaLoc(t)
	tm := time.Date(2026, 12, 7, 14, 15, 0, 0, loc)
	if got := FormatLine(tm, 21.374); got != "2026-12-07 14:15+01:00 21.37" {
		t.Fatalf("got %q", got)
	}
	// summer time carries +02:00
	tm = time.Date(2026, 7, 7, 14, 15, 0, 0, loc)
	if got := FormatLine(tm, 25.0); got != "2026-07-07 14:15+02:00 25.00" {
		t.Fatalf("got %q", got)
	}
}

func TestLoadSkipsMalformedAndTailReads(t *testing.T) {
	loc := viennaLoc(t)
	fixClock(t, time.Date(2026, 12, 7, 15, 0, 0, 0, loc))
	path := filepath.Join(t.TempDir(), "temperature_log")
	content := strings.Join([]string{
		"2026-12-01 00:00+01:00 10.00",
		"garbage line",
		"",
		"2026-12-06 12:00+01:00 20.00",
		"2026-12-07 14:15+01:00 21.37",
		"2026-12-07 14:30+01:00 21.55",
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := Load(path, loc, 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	entries := store.Entries()
	if len(entries) != 4 {
		t.Fatalf("got %d entries, want 4: %+v", len(entries), entries)
	}
	if entries[len(entries)-1].TempC != 21.55 {
		t.Fatalf("last = %+v", entries[len(entries)-1])
	}
}

func TestLoadMissingFileStartsEmpty(t *testing.T) {
	loc := viennaLoc(t)
	store, err := Load(filepath.Join(t.TempDir(), "does-not-exist"), loc, 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(store.Entries()) != 0 {
		t.Fatalf("expected empty store, got %+v", store.Entries())
	}
}

func TestLoadWindowFiltersOldEntries(t *testing.T) {
	loc := viennaLoc(t)
	path := filepath.Join(t.TempDir(), "temperature_log")
	// an entry from 8 days ago must be dropped
	old := time.Now().Add(-8 * 24 * time.Hour).In(loc)
	recent := time.Now().Add(-1 * time.Hour).In(loc)
	content := FormatLine(old, 10) + "\n" + FormatLine(recent, 20) + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := Load(path, loc, 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	entries := store.Entries()
	if len(entries) != 1 || entries[0].TempC != 20 {
		t.Fatalf("expected only the recent entry, got %+v", entries)
	}
}

func TestAppendFsyncedLineAndClockGuard(t *testing.T) {
	loc := viennaLoc(t)
	fixClock(t, time.Date(2026, 12, 7, 15, 0, 0, 0, loc))
	path := filepath.Join(t.TempDir(), "temperature_log")
	store, err := Load(path, loc, 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	t1 := time.Date(2026, 12, 7, 14, 15, 0, 0, loc)
	if err := store.Append(t1, 21.374); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "2026-12-07 14:15+01:00 21.37\n" {
		t.Fatalf("file = %q", raw)
	}

	// a slot before the last entry is refused (clock jumped backwards)
	t0 := t1.Add(-15 * time.Minute)
	if err := store.Append(t0, 21.0); err == nil {
		t.Fatal("expected the clock guard to refuse an older timestamp")
	}
	raw, _ = os.ReadFile(path)
	if string(raw) != "2026-12-07 14:15+01:00 21.37\n" {
		t.Fatalf("guard failed, file = %q", raw)
	}

	// the same slot twice is refused too (clock stepped back by < 15 min)
	if err := store.Append(t1, 21.0); err == nil {
		t.Fatal("expected the guard to refuse the same slot twice")
	}

	// the next slot appends normally
	if err := store.Append(t1.Add(15*time.Minute), 21.5); err != nil {
		t.Fatal(err)
	}
	if got := len(store.Entries()); got != 2 {
		t.Fatalf("entries = %d, want 2", got)
	}
}

// A long history (2 years, larger than the tail chunk) loads only the window,
// and old-format lines before the switch still count.
func TestLoadTailOfLargeFile(t *testing.T) {
	loc := viennaLoc(t)
	end := time.Date(2026, 12, 7, 15, 0, 0, 0, loc)
	fixClock(t, end)
	var b strings.Builder
	switchAt := end.Add(-3 * 24 * time.Hour) // old format before, new after
	for ts := end.Add(-2 * 365 * 24 * time.Hour); !ts.After(end); ts = ts.Add(15 * time.Minute) {
		if ts.Before(switchAt) {
			b.WriteString(ts.In(loc).Format("2006-01-02 15:04") + " 20.00\n")
		} else {
			b.WriteString(FormatLine(ts.In(loc), 21) + "\n")
		}
	}
	path := filepath.Join(t.TempDir(), "temperature_log")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := Load(path, loc, 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	entries := store.Entries()
	// 7 days × 96 slots, plus the slot exactly at the cutoff
	if len(entries) != 7*96+1 {
		t.Fatalf("got %d entries, want %d", len(entries), 7*96+1)
	}
	if !entries[len(entries)-1].Time.Equal(end) {
		t.Fatalf("last entry %v, want %v", entries[len(entries)-1].Time, end)
	}
	if entries[0].TempC != 20 {
		t.Fatalf("oldest entry should be an old-format line, got %+v", entries[0])
	}
}
