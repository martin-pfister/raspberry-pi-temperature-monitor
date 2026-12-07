// Package logstore handles the append-only temperature log:
// data/temperature_log. Lines look like
//
//	2026-12-07 14:15+01:00 21.37   (new format, with UTC offset)
//	2026-12-07 14:15 21.37         (old format, parsed as local time)
//
// Old lines without an offset are still parsed as local time in the
// configured time zone; malformed lines are skipped. Every appended line is
// fsynced once — the only thing the application writes to disk.
package logstore

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	layoutOffset = "2006-01-02 15:04-07:00"
	layoutPlain  = "2006-01-02 15:04"
	// MaxTemp / MinTemp bound plausible readings; anything outside is
	// treated as a malformed line.
	MaxTemp = 200.0
	MinTemp = -100.0
)

// now is the clock used for the in-RAM window (replaced in tests).
var now = time.Now

// Entry is one logged temperature.
type Entry struct {
	Time  time.Time
	TempC float64
}

// ParseLine parses one log line (new or old format) in the given location.
func ParseLine(line string, loc *time.Location) (Entry, error) {
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) < 3 {
		return Entry{}, errors.New("not a log line")
	}
	temp, err := strconv.ParseFloat(fields[len(fields)-1], 64)
	if err != nil || math.IsNaN(temp) || math.IsInf(temp, 0) ||
		temp > MaxTemp || temp < MinTemp {
		return Entry{}, fmt.Errorf("malformed temperature in %q", line)
	}
	stamp := strings.Join(fields[:len(fields)-1], " ")
	if t, err := time.ParseInLocation(layoutOffset, stamp, loc); err == nil {
		return Entry{Time: t, TempC: temp}, nil
	}
	t, err := time.ParseInLocation(layoutPlain, stamp, loc)
	if err != nil {
		return Entry{}, fmt.Errorf("malformed timestamp in %q", line)
	}
	return Entry{Time: t, TempC: temp}, nil
}

// FormatLine renders a log line in the new format (with UTC offset).
func FormatLine(t time.Time, temp float64) string {
	return fmt.Sprintf("%s %.2f", t.Format(layoutOffset), temp)
}

// Store owns the log file: it loads the tail at startup and appends fsynced
// lines. Entries() hands the recent history to the web page.
type Store struct {
	path string
	loc  *time.Location
	// window is how much history to keep in RAM (and to read at startup).
	window time.Duration

	mu      sync.Mutex
	f       *os.File
	entries []Entry // within window, oldest first
	last    Entry
	hasLast bool
}

// Load reads only the end of the log file (roughly one window's worth of
// lines) and keeps the entries newer than window. A missing file is not an
// error — the store starts empty.
func Load(path string, loc *time.Location, window time.Duration) (*Store, error) {
	s := &Store{path: path, loc: loc, window: window}
	entries, err := s.readTail()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	cutoff := now().Add(-window)
	for _, e := range entries {
		s.add(e, cutoff)
	}
	return s, nil
}

// readTail reads the last lines of the file: at most tailBytes, dropping the
// first (possibly partial) line of that chunk.
func (s *Store) readTail() ([]Entry, error) {
	f, err := os.Open(s.path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a directory", s.path)
	}
	// ~30 bytes per 15-min line; read generously, then trim to the window.
	const tailBytes = 64 * 1024
	size := info.Size()
	if size > tailBytes {
		if _, err := f.Seek(-tailBytes, 2); err != nil {
			return nil, err
		}
	}
	raw := make([]byte, int(min64(tailBytes, size)))
	n, err := f.Read(raw)
	if err != nil && n == 0 {
		return nil, err
	}
	lines := strings.Split(string(raw[:n]), "\n")
	// the first chunk line may be a partial line — skip it
	if size > tailBytes {
		lines = lines[1:]
	}
	var entries []Entry
	for _, line := range lines {
		e, err := ParseLine(line, s.loc)
		if err != nil {
			continue // malformed/blank lines are skipped
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// add inserts an entry if it is inside the window, updating the "last"
// marker used by Append's clock guard.
func (s *Store) add(e Entry, cutoff time.Time) {
	if e.Time.Before(cutoff) {
		return
	}
	s.entries = append(s.entries, e)
	if !s.hasLast || e.Time.After(s.last.Time) {
		s.last = e
		s.hasLast = true
	}
}

// Entries returns the stored history (a copy), oldest first.
func (s *Store) Entries() []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Entry, len(s.entries))
	copy(out, s.entries)
	return out
}

// Append appends one line (fsynced) unless t is not after the last logged
// entry — the Pi has no RTC, so the clock can jump backwards at boot, and a
// clock step must never produce the same slot twice.
func (s *Store) Append(t time.Time, temp float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hasLast && !t.After(s.last.Time) {
		return fmt.Errorf("slot %s is not after the last logged entry %s — not writing",
			t.Format(time.RFC3339), s.last.Time.Format(time.RFC3339))
	}
	if s.f == nil {
		f, err := os.OpenFile(s.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		s.f = f
	}
	line := FormatLine(t, temp)
	if _, err := s.f.WriteString(line + "\n"); err != nil {
		return err
	}
	if err := s.f.Sync(); err != nil {
		return err
	}
	e := Entry{Time: t, TempC: temp}
	s.entries = append(s.entries, e)
	s.last = e
	s.hasLast = true
	s.trim()
	return nil
}

// trim drops entries that fell out of the window (oldest first).
func (s *Store) trim() {
	if len(s.entries) == 0 {
		return
	}
	cutoff := now().Add(-s.window)
	i := 0
	for i < len(s.entries) && s.entries[i].Time.Before(cutoff) {
		i++
	}
	if i > 0 {
		s.entries = append([]Entry(nil), s.entries[i:]...)
	}
}

// Close closes the open log file, if any.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.f == nil {
		return nil
	}
	err := s.f.Close()
	s.f = nil
	return err
}

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
