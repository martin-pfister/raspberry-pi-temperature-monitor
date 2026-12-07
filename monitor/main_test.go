package main

import (
	"errors"
	"testing"
	"time"
	_ "time/tzdata" // Europe/Vienna must resolve in tests
)

func TestPushMessage(t *testing.T) {
	if got, want := PushMessage("de", 21.37, nil), "Aktuelle Temperatur: 21.37°C"; got != want {
		t.Errorf("de: got %q, want %q", got, want)
	}
	if got, want := PushMessage("en", 21.37, nil), "Current temperature: 21.37°C"; got != want {
		t.Errorf("en: got %q, want %q", got, want)
	}
	err := errors.New("no sensor")
	if got, want := PushMessage("de", 0, err), "Sensor nicht erreichbar!"; got != want {
		t.Errorf("de unreachable: got %q, want %q", got, want)
	}
	if got, want := PushMessage("en", 0, err), "Sensor unreachable!"; got != want {
		t.Errorf("en unreachable: got %q, want %q", got, want)
	}
}

func TestSelectForSlot(t *testing.T) {
	slot := time.Date(2026, 12, 7, 14, 15, 0, 0, time.UTC)

	// that minute's reading
	r := reading{At: slot, RawC: 21}
	if got, ok := selectForSlot(r, slot); !ok || got != r {
		t.Fatalf("slot-minute reading not selected: %v %v", got, ok)
	}
	// fallback: latest reading within the last 5 minutes
	r = reading{At: slot.Add(-4 * time.Minute), RawC: 21}
	if _, ok := selectForSlot(r, slot); !ok {
		t.Fatal("fallback reading not selected")
	}
	// exactly 5 minutes old is too old
	r = reading{At: slot.Add(-5 * time.Minute), RawC: 21}
	if _, ok := selectForSlot(r, slot); ok {
		t.Fatal("reading older than 5 minutes must not be selected")
	}
	// a clearly future reading does not qualify
	r = reading{At: slot.Add(time.Minute), RawC: 21}
	if _, ok := selectForSlot(r, slot); ok {
		t.Fatal("reading from the future must not be selected")
	}
	// no reading at all
	if _, ok := selectForSlot(reading{}, slot); ok {
		t.Fatal("empty reading must not be selected")
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	t.Setenv("TZ", "")
	t.Setenv("WEBSITE_LANG", "")
	t.Setenv("SENSOR_OFFSET", "")
	t.Setenv("SITE_TITLE", "")
	t.Setenv("PUSHOVER_TOKEN", "")
	t.Setenv("PUSHOVER_USER", "")
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Title != "Temperatur" || cfg.Lang != "de" || cfg.Offset != 0 {
		t.Fatalf("defaults wrong: %+v", cfg)
	}
	if cfg.Loc.String() != "Europe/Vienna" {
		t.Fatalf("tz = %s", cfg.Loc)
	}
	if cfg.Push != nil {
		t.Fatal("push must be disabled without credentials")
	}
}

func TestLoadConfigInvalid(t *testing.T) {
	t.Setenv("TZ", "Europe/Vienna")
	t.Setenv("WEBSITE_LANG", "fr")
	if _, err := loadConfig(); err == nil {
		t.Fatal("expected an error for WEBSITE_LANG=fr")
	}
	t.Setenv("WEBSITE_LANG", "de")
	t.Setenv("SENSOR_OFFSET", "abc")
	if _, err := loadConfig(); err == nil {
		t.Fatal("expected an error for SENSOR_OFFSET=abc")
	}
	t.Setenv("SENSOR_OFFSET", "-0.72")
	t.Setenv("TZ", "Mars/Olympus")
	if _, err := loadConfig(); err == nil {
		t.Fatal("expected an error for TZ=Mars/Olympus")
	}
}

func TestLoadConfigPush(t *testing.T) {
	t.Setenv("TZ", "Europe/Vienna")
	t.Setenv("WEBSITE_LANG", "en")
	t.Setenv("SENSOR_OFFSET", "")
	t.Setenv("PUSHOVER_TOKEN", "tok")
	t.Setenv("PUSHOVER_USER", "usr")
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Push == nil || cfg.Push.Token != "tok" || cfg.Push.User != "usr" {
		t.Fatalf("push client wrong: %+v", cfg.Push)
	}
	// only one credential set -> disabled
	t.Setenv("PUSHOVER_USER", "")
	cfg, err = loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Push != nil {
		t.Fatal("push must stay disabled with only one credential")
	}
}
