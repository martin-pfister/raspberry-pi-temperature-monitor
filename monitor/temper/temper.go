// Package temper reads PCsensor TEMPer USB thermometers through the kernel
// hidraw interface (/dev/hidraw*), with the Go standard library only.
//
// The supported-device table and the query/decode protocol follow
// github.com/ccwienk/temper (temper.py by Pham Urwen, MIT license).
// Only the metal sticks from that table are supported here; the firmware
// string reported by the stick decides the divisor — an unknown firmware is
// never guessed at.
package temper

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

// 8-byte HID report commands, sent as-is with write(2) on the hidraw node.
var (
	firmwareQuery    = []byte{0x01, 0x86, 0xff, 0x01, 0x00, 0x00, 0x00, 0x00}
	temperatureQuery = []byte{0x01, 0x80, 0x33, 0x01, 0x00, 0x00, 0x00, 0x00}
)

// replyMarker are the first two bytes of a temperature reply report. Replies
// sometimes arrive with leftover firmware bytes in front, so the reply is
// located by this marker (falling back to offset 0, as temper.py does).
var replyMarker = []byte{0x80, 0x02}

// ErrNoValue is returned when the stick answers 0x4e20 — its "no value" code.
var ErrNoValue = errors.New("sensor reports no value (0x4e20)")

// usbID identifies a USB device (vendor:product).
type usbID struct {
	Vendor  uint16
	Product uint16
}

// firmware is one entry of the supported-firmware table. The signed
// big-endian 16-bit value at bytes 2-3 of the temperature reply, divided by
// divisor, is the temperature in °C.
type firmware struct {
	prefix  string
	divisor float64
}

// firmwareTable lists the metal TEMPer sticks only (no humidity/TEMPer2
// plastic devices), as in ccwienk/temper's supported-devices table.
var firmwareTable = map[usbID][]firmware{
	{0x0c45, 0x7401}: {
		{"TEMPerF1.2", 256},
		{"TEMPerF1.4", 256},
		{"TEMPer1F1.", 256},
	},
	{0x413d, 0x2107}: {
		{"TEMPerGold_V3.1", 100},
	},
	{0x1a86, 0xe025}: {
		{"TEMPerGold_V3.3", 100},
		{"TEMPerGold_V3.4", 100},
	},
	{0x3553, 0xa001}: {
		{"TEMPerGold_V3.5", 100},
	},
}

// KnownID reports whether a USB vendor:product id is a supported sensor.
func KnownID(vendor, product uint16) bool {
	_, ok := firmwareTable[usbID{vendor, product}]
	return ok
}

// matchFirmware maps the firmware reply string to the divisor. The firmware
// string may span several 8-byte reports and repeat itself (e.g.
// "TEMPerF1.4MPerF1"), so only the prefix is matched.
func matchFirmware(fwString string) (string, float64, error) {
	for _, entries := range firmwareTable {
		for _, f := range entries {
			if strings.HasPrefix(fwString, f.prefix) {
				return f.prefix, f.divisor, nil
			}
		}
	}
	return "", 0, fmt.Errorf("unknown firmware %q", fwString)
}

// Decode turns a firmware reply string and the raw temperature reply bytes
// into a temperature in °C. Unknown firmware is rejected (with the firmware
// string and the raw hex in the error) — never guessed at.
func Decode(fwString string, data []byte) (float64, error) {
	_, divisor, err := matchFirmware(fwString)
	if err != nil {
		return 0, fmt.Errorf("%w (data hex: %x)", err, data)
	}
	if len(data) < 4 {
		return 0, fmt.Errorf("short temperature reply (data hex: %x)", data)
	}
	off := findReply(data)
	if off+4 > len(data) {
		return 0, fmt.Errorf("short temperature reply (data hex: %x)", data)
	}
	if data[off+2] == 0x4e && data[off+3] == 0x20 {
		return 0, ErrNoValue
	}
	value := int16(binary.BigEndian.Uint16(data[off+2 : off+4]))
	return float64(value) / divisor, nil
}

// findReply locates the temperature reply inside the read buffer: the first
// occurrence of the reply marker, or offset 0 when the marker is absent.
func findReply(data []byte) int {
	if i := bytes.Index(data, replyMarker); i >= 0 && i+4 <= len(data) {
		return i
	}
	return 0
}

// CleanFirmware trims trailing NUL bytes and whitespace from a firmware
// reply, keeping it a printable string.
func CleanFirmware(fw []byte) string {
	return strings.Trim(string(fw), " \x00")
}
