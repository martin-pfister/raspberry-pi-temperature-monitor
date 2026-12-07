package temper

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Recorded from the real stick (0c45:7401, TEMPerV1.4) on 2026-12-07 with
// the old firmware/data protocol probe (write + read until silence):
// firmware reply "TEMPerF1.4MPerF1" (hex 54454d50657246312e344d5065724631),
// data reply 80 02 17 40 ... -> 0x1740 / 256 = 23.25 °C, which matched the
// old pcsensor reading exactly.
const (
	recFwF14   = "TEMPerF1.4MPerF1"
	recDataF14 = "\x80\x02\x17\x40erF1" // trailing bytes are leftover firmware data
)

func TestDecodeRecordedTemperF14(t *testing.T) {
	temp, err := Decode(recFwF14, []byte(recDataF14))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if temp != 23.25 {
		t.Fatalf("got %.4f, want 23.25", temp)
	}
}

// Leftover firmware report bytes can precede the temperature reply; the
// reply marker locates the value.
func TestDecodeContaminatedReply(t *testing.T) {
	data := append([]byte("MPerF"), []byte(recDataF14)...) // junk without the marker
	temp, err := Decode(recFwF14, data)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if temp != 23.25 {
		t.Fatalf("got %.4f, want 23.25", temp)
	}
}

func TestDecodeNoValue(t *testing.T) {
	// 0x4e20 = "no value" reported by the stick
	_, err := Decode(recFwF14, []byte("\x80\x02\x4e\x20\x00\x00\x00\x00"))
	if !errors.Is(err, ErrNoValue) {
		t.Fatalf("got %v, want ErrNoValue", err)
	}
}

func TestDecodeShortReply(t *testing.T) {
	if _, err := Decode(recFwF14, []byte("\x80\x02\x17")); err == nil {
		t.Fatal("expected an error for a short reply")
	}
	if _, err := Decode(recFwF14, nil); err == nil {
		t.Fatal("expected an error for an empty reply")
	}
}

// Synthetic bytes for the ÷100 gold sticks (same format as TEMPerF1.x,
// but divisor 100): 0x0bc0 = 3008 / 100 = 30.08 °C. No gold stick was
// available on hardware; the format follows ccwienk/temper's table.
func TestDecodeGoldSticks(t *testing.T) {
	cases := []struct{ firmware string }{
		{"TEMPerGold_V3.1"},
		{"TEMPerGold_V3.3"},
		{"TEMPerGold_V3.4"},
		{"TEMPerGold_V3.5"},
	}
	for _, c := range cases {
		temp, err := Decode(c.firmware, []byte("\x80\x02\x0b\xc0\x00\x00\x00\x00"))
		if err != nil {
			t.Fatalf("%s: decode: %v", c.firmware, err)
		}
		if temp != 30.08 {
			t.Fatalf("%s: got %.4f, want 30.08", c.firmware, temp)
		}
	}
}

func TestDecodeNegativeTemperature(t *testing.T) {
	// 0xfc00 = -1024 / 256 = -4.00 °C
	temp, err := Decode("TEMPerF1.2", []byte("\x80\x02\xfc\x00\x00\x00\x00\x00"))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if temp != -4 {
		t.Fatalf("got %.4f, want -4", temp)
	}
}

func TestDecodeTemper1F1(t *testing.T) {
	// TEMPer1V1.1 reports "TEMPer1F1.1Per1F" — prefix "TEMPer1F1." matches
	temp, err := Decode("TEMPer1F1.1Per1F", []byte("\x80\x02\x19\x00\x00\x00\x00\x00"))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if temp != 25.0 {
		t.Fatalf("got %.4f, want 25.0", temp)
	}
}

func TestDecodeUnknownFirmwareRejected(t *testing.T) {
	// e.g. the plastic TEMPer2 — not in our metal-only table
	_, err := Decode("TEMPerX_V3.3", []byte("\x80\x02\x0b\xb8\x00\x00\x00\x00"))
	if err == nil {
		t.Fatal("expected an error for an unknown firmware")
	}
	if !strings.Contains(err.Error(), "TEMPerX_V3.3") {
		t.Fatalf("error must show the firmware string: %v", err)
	}
	if !strings.Contains(err.Error(), "80020bb800000000") {
		t.Fatalf("error must show the raw hex: %v", err)
	}
}

func TestKnownID(t *testing.T) {
	known := [][2]uint16{{0x0c45, 0x7401}, {0x413d, 0x2107}, {0x1a86, 0xe025}, {0x3553, 0xa001}}
	for _, id := range known {
		if !KnownID(id[0], id[1]) {
			t.Fatalf("%04x:%04x should be known", id[0], id[1])
		}
	}
	unknown := [][2]uint16{{0x0c45, 0x7402}, {0x1a86, 0x5523}, {0x04d9, 0xf5fe}}
	for _, id := range unknown {
		if KnownID(id[0], id[1]) {
			t.Fatalf("%04x:%04x should be unknown", id[0], id[1])
		}
	}
}

func TestCleanFirmware(t *testing.T) {
	got := CleanFirmware([]byte("TEMPerF1.4\x00\x00 "))
	if got != "TEMPerF1.4" {
		t.Fatalf("got %q", got)
	}
}

// FindDevices against a fake /sys tree shaped like the real one: HID devices
// under /sys/bus/hid/devices (symlinks), interfaces as their parents. The
// hidraw of interface 1 wins; devices without a hidraw node are skipped;
// unknown IDs are skipped.
func TestFindDevices(t *testing.T) {
	sys := t.TempDir()
	dev := t.TempDir()

	mk := func(rel string, content string) {
		path := filepath.Join(sys, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mkDir := func(rel string) {
		if err := os.MkdirAll(filepath.Join(sys, rel), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// the sensor on bus 1, device 86: interface 0 (hidraw0), interface 1 (hidraw1)
	hid0 := "devices/usb1/1-1/1-1.5/1-1.5:1.0/0003:0C45:7401.0009"
	hid1 := "devices/usb1/1-1/1-1.5/1-1.5:1.1/0003:0C45:7401.000A"
	mkDir(hid0 + "/hidraw/hidraw0")
	mkDir(hid1 + "/hidraw/hidraw1")
	mk("devices/usb1/1-1/1-1.5/idVendor", "0c45\n")
	mk("devices/usb1/1-1/1-1.5/idProduct", "7401\n")
	mk("devices/usb1/1-1/1-1.5/product", "TEMPerV1.4\n")
	mk("devices/usb1/1-1/1-1.5/busnum", "1\n")
	mk("devices/usb1/1-1/1-1.5/devnum", "86\n")
	mk("devices/usb1/1-1/1-1.5/1-1.5:1.0/bInterfaceNumber", "0\n")
	mk("devices/usb1/1-1/1-1.5/1-1.5:1.1/bInterfaceNumber", "1\n")
	// /sys/bus/hid/devices/ entries are symlinks to the real HID devices
	mkDir("bus/hid/devices")
	if err := os.Symlink("../../../"+hid0, filepath.Join(sys, "bus/hid/devices/0003:0C45:7401.0009")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../"+hid1, filepath.Join(sys, "bus/hid/devices/0003:0C45:7401.000A")); err != nil {
		t.Fatal(err)
	}
	// an unsupported device
	mk("devices/usb1/1-1/1-1.1/idVendor", "04d9\n")
	mk("devices/usb1/1-1/1-1.1/idProduct", "f5fe\n")
	mkDir("devices/usb1/1-1/1-1.1/1-1.1:1.0/0003:04D9:F5FE.0002/hidraw/hidraw2")

	devices, err := FindDevices(sys, dev)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 {
		t.Fatalf("got %d devices, want 1: %+v", len(devices), devices)
	}
	if devices[0].Node != filepath.Join(dev, "hidraw1") {
		t.Fatalf("node = %q, want interface 1's hidraw1", devices[0].Node)
	}
	if devices[0].Name != "TEMPerV1.4" {
		t.Fatalf("name = %q", devices[0].Name)
	}
	if devices[0].Vendor != 0x0c45 || devices[0].Product != 0x7401 {
		t.Fatalf("ids = %04x:%04x", devices[0].Vendor, devices[0].Product)
	}

	// interface 1 has no hidraw node -> fall back to interface 0's
	if err := os.RemoveAll(filepath.Join(sys, hid1, "hidraw")); err != nil {
		t.Fatal(err)
	}
	devices, err = FindDevices(sys, dev)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].Node != filepath.Join(dev, "hidraw0") {
		t.Fatalf("fallback failed: %+v", devices)
	}

	// no hidraw node at all -> no device
	if err := os.RemoveAll(filepath.Join(sys, hid0, "hidraw")); err != nil {
		t.Fatal(err)
	}
	devices, err = FindDevices(sys, dev)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 0 {
		t.Fatalf("expected no devices, got %+v", devices)
	}
}

func TestOptionsDefaults(t *testing.T) {
	o := Options{}.withDefaults()
	if o.SilenceFirmware != 200*time.Millisecond || o.SilenceTemp != 100*time.Millisecond ||
		o.Attempts != 10 || o.MaxBytes != 256 {
		t.Fatalf("unexpected defaults: %+v", o)
	}
}

// Two readers of the same node are serialised: the second waits for the
// first and gives up after its timeout.
func TestLockNodeSerialisesReaders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hidraw-stand-in")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := lockNode(a, time.Second); err != nil {
		t.Fatal(err)
	}
	b, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	start := time.Now()
	if err := lockNode(b, 200*time.Millisecond); err == nil {
		t.Fatal("second reader got the lock while the first holds it")
	}
	if waited := time.Since(start); waited < 200*time.Millisecond {
		t.Fatalf("gave up after %s, before its timeout", waited)
	}
	a.Close() // closing releases the lock
	if err := lockNode(b, time.Second); err != nil {
		t.Fatalf("lock not released by close: %v", err)
	}
}
