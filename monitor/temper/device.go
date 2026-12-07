package temper

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Options tunes the hidraw read timeouts (same defaults as temper.py).
type Options struct {
	// SilenceFirmware is the read-silence window for firmware reports.
	SilenceFirmware time.Duration
	// SilenceTemp is the read-silence window for temperature reports.
	SilenceTemp time.Duration
	// Attempts is how often the firmware query is retried (answers
	// sometimes arrive incomplete — see urwen/temper issue #9).
	Attempts int
	// MaxBytes caps how much is collected per read phase.
	MaxBytes int
	// LockTimeout is how long to wait for another reader of the same node.
	LockTimeout time.Duration
}

func (o Options) withDefaults() Options {
	if o.SilenceFirmware <= 0 {
		o.SilenceFirmware = 200 * time.Millisecond
	}
	if o.SilenceTemp <= 0 {
		o.SilenceTemp = 100 * time.Millisecond
	}
	if o.Attempts <= 0 {
		o.Attempts = 10
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = 256
	}
	if o.LockTimeout <= 0 {
		o.LockTimeout = 10 * time.Second
	}
	return o
}

// Device describes one supported sensor found on the system.
type Device struct {
	SysPath string // e.g. /sys/bus/usb/devices/1-1.5
	Node    string // e.g. /dev/hidraw1 (hidraw node of USB interface 1)
	Vendor  uint16
	Product uint16
	Name    string // product string, e.g. "TEMPerV1.4"

	busnum int // USB bus number (sorting only)
	devnum int // USB device number (sorting only)
}

// FindDevices scans sysRoot (normally /sys) for HID devices whose
// vendor:product is in the supported table and returns them sorted by
// bus/device number. hidraw node names are resolved against devRoot
// (normally /dev).
//
// The HID devices are found under sysRoot/bus/hid/devices (names like
// "0003:0C45:7401.0009" — 0003 is the USB HID bus); the parent directory of
// such a device is the USB interface it belongs to, and its parent the USB
// device.
//
// Per device, the hidraw node of USB interface 1 is used (that is the
// interface the TEMPer protocol answers on); if interface 1 has none, any
// other hidraw node of the device is used.
func FindDevices(sysRoot, devRoot string) ([]Device, error) {
	hidPath := filepath.Join(sysRoot, "bus", "hid", "devices")
	entries, err := os.ReadDir(hidPath)
	if err != nil {
		return nil, fmt.Errorf("cannot list %s: %w", hidPath, err)
	}
	byUSBDev := map[string][]hidrawByInterface{} // usb device dir -> hidraw nodes per interface
	var order []string                           // usb device dirs, in first-seen order
	for _, entry := range entries {
		// name: <busType>:<vendor>:<product>.<instance>, busType 0003 = USB
		parts := strings.SplitN(entry.Name(), ":", 3)
		if len(parts) != 3 || parts[0] != "0003" {
			continue
		}
		vendor, err := strconv.ParseUint(parts[1], 16, 16)
		if err != nil {
			continue
		}
		product, err := strconv.ParseUint(strings.SplitN(parts[2], ".", 2)[0], 16, 16)
		if err != nil {
			continue
		}
		if !KnownID(uint16(vendor), uint16(product)) {
			continue
		}
		hidDevDir, err := filepath.EvalSymlinks(filepath.Join(hidPath, entry.Name()))
		if err != nil {
			continue
		}
		nodes, err := listHidraw(hidDevDir)
		if err != nil || len(nodes) == 0 {
			continue // no hidraw node (driver detached or not bound yet)
		}
		ifaceDir := filepath.Dir(hidDevDir)
		iface := interfaceNumber(ifaceDir)
		usbDevDir := filepath.Dir(ifaceDir)
		if _, ok := byUSBDev[usbDevDir]; !ok {
			order = append(order, usbDevDir)
		}
		byUSBDev[usbDevDir] = append(byUSBDev[usbDevDir], hidrawByInterface{iface: iface, nodes: nodes})
	}

	var devices []Device
	for _, usbDevDir := range order {
		nodes := byUSBDev[usbDevDir]
		dev := Device{
			SysPath: usbDevDir,
			Vendor:  readHexFile(filepath.Join(usbDevDir, "idVendor")),
			Product: readHexFile(filepath.Join(usbDevDir, "idProduct")),
			Name:    readFile(filepath.Join(usbDevDir, "product")),
		}
		if bus, err := strconv.Atoi(readFile(filepath.Join(usbDevDir, "busnum"))); err == nil {
			dev.busnum = bus
		}
		if num, err := strconv.Atoi(readFile(filepath.Join(usbDevDir, "devnum"))); err == nil {
			dev.devnum = num
		}
		dev.Node = chooseHidrawNode(nodes, devRoot)
		if dev.Node == "" {
			continue
		}
		devices = append(devices, dev)
	}
	sort.Slice(devices, func(i, j int) bool {
		return devices[i].busnum < devices[j].busnum ||
			(devices[i].busnum == devices[j].busnum && devices[i].devnum < devices[j].devnum)
	})
	return devices, nil
}

type hidrawByInterface struct {
	iface int
	nodes []string // hidraw basenames, sorted
}

// listHidraw collects the hidraw basenames directly below a HID device.
func listHidraw(hidDevDir string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(hidDevDir, "hidraw"))
	if err != nil {
		return nil, err
	}
	var nodes []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "hidraw") {
			nodes = append(nodes, e.Name())
		}
	}
	sort.Strings(nodes)
	return nodes, nil
}

// interfaceNumber reads bInterfaceNumber from a USB interface directory,
// falling back to parsing the directory name (…:1.1).
func interfaceNumber(ifaceDir string) int {
	if n, err := strconv.Atoi(readFile(filepath.Join(ifaceDir, "bInterfaceNumber"))); err == nil {
		return n
	}
	base := filepath.Base(ifaceDir)
	if i := strings.LastIndex(base, "."); i >= 0 {
		if n, err := strconv.Atoi(base[i+1:]); err == nil {
			return n
		}
	}
	return -1
}

// chooseHidrawNode picks the hidraw node of USB interface 1 if present,
// otherwise any other interface's last node (as temper.py does). Returns
// the /dev path, or "" when there is nothing.
func chooseHidrawNode(nodes []hidrawByInterface, devRoot string) string {
	for _, n := range nodes {
		if n.iface == 1 && len(n.nodes) > 0 {
			return filepath.Join(devRoot, n.nodes[len(n.nodes)-1])
		}
	}
	for _, n := range nodes {
		if len(n.nodes) > 0 {
			return filepath.Join(devRoot, n.nodes[len(n.nodes)-1])
		}
	}
	return ""
}

// Result is one sensor reading.
type Result struct {
	Firmware string // e.g. "TEMPerF1.4"
	RawHex   string // hex of the temperature reply bytes
	TempC    float64
	Node     string
}

// Read opens the hidraw node, sends the firmware and temperature queries and
// decodes the temperature. The node is always closed, even on error.
func Read(node string, opts Options) (Result, error) {
	opts = opts.withDefaults()
	f, err := os.OpenFile(node, os.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		return Result{}, fmt.Errorf("open %s: %w", node, err)
	}
	defer f.Close()
	// hidraw hands every input report to every open file of the node, so two
	// readers at the same time (the service and a `docker compose exec ...
	// read` one-off) would see each other's replies. An exclusive flock on
	// the node serialises them; it is released when f is closed.
	if err := lockNode(f, opts.LockTimeout); err != nil {
		return Result{}, err
	}
	// While waiting for the lock, this file has already received the other
	// reader's replies (hidraw delivers every report to every open file).
	// Drop them, or they would be parsed as this reader's answers.
	if _, err := readReports(f, drainSilence, 4096); err != nil {
		return Result{}, fmt.Errorf("drain stale reports: %w", err)
	}

	// Firmware: query and retry until more than one report arrives.
	var fw []byte
	for attempt := 0; attempt < opts.Attempts; attempt++ {
		if _, err := f.Write(firmwareQuery); err != nil {
			return Result{}, fmt.Errorf("write firmware query: %w", err)
		}
		reply, err := readReports(f, opts.SilenceFirmware, opts.MaxBytes)
		if err != nil {
			return Result{}, fmt.Errorf("read firmware: %w", err)
		}
		fw = reply
		if len(fw) == 0 {
			return Result{}, errors.New("cannot read device firmware identifier")
		}
		if len(fw) > 8 {
			break
		}
	}
	fwString := CleanFirmware(fw)

	// Temperature.
	if _, err := f.Write(temperatureQuery); err != nil {
		return Result{}, fmt.Errorf("write temperature query: %w", err)
	}
	data, err := readReports(f, opts.SilenceTemp, opts.MaxBytes)
	if err != nil {
		return Result{}, fmt.Errorf("read temperature: %w", err)
	}
	temp, err := Decode(fwString, data)
	if err != nil {
		return Result{Firmware: fwString, Node: node}, err
	}
	return Result{
		Firmware: fwString,
		RawHex:   fmt.Sprintf("%x", data),
		TempC:    temp,
		Node:     node,
	}, nil
}

// drainSilence is how long the input queue must stay empty before a read
// starts: queued reports are already there, so a short wait suffices.
const drainSilence = 20 * time.Millisecond

// lockNode takes an exclusive flock on the open node, waiting up to timeout.
// It goes through SyscallConn: f.Fd() would switch the file to blocking
// mode and break the read deadlines below.
func lockNode(f *os.File, timeout time.Duration) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return fmt.Errorf("lock %s: %w", f.Name(), err)
	}
	deadline := time.Now().Add(timeout)
	for {
		var lockErr error
		if err := rc.Control(func(fd uintptr) {
			lockErr = syscall.Flock(int(fd), syscall.LOCK_EX|syscall.LOCK_NB)
		}); err != nil {
			return fmt.Errorf("lock %s: %w", f.Name(), err)
		}
		if lockErr == nil {
			return nil
		}
		if !errors.Is(lockErr, syscall.EWOULDBLOCK) {
			return fmt.Errorf("lock %s: %w", f.Name(), lockErr)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("lock %s: still in use by another reader after %s", f.Name(), timeout)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// readReports collects 8-byte hidraw reports until `silence` passes without
// new data (the end of the reply stream), bounded by maxBytes. Deadlines are
// enforced with f.SetReadDeadline, which works because hidraw nodes are
// pollable.
func readReports(f *os.File, silence time.Duration, maxBytes int) ([]byte, error) {
	var out []byte
	chunk := make([]byte, 8)
	for len(out) < maxBytes {
		if err := f.SetReadDeadline(time.Now().Add(silence)); err != nil {
			return nil, fmt.Errorf("device does not support read deadlines: %w", err)
		}
		n, err := f.Read(chunk)
		if n > 0 {
			out = append(out, chunk[:n]...)
		}
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				break // the expected silence at the end of the stream
			}
			return nil, err
		}
	}
	return out, nil
}

func readFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// readHexFile reads a hexadecimal sysfs attribute (0 on error).
func readHexFile(path string) uint16 {
	v, err := strconv.ParseUint(readFile(path), 16, 16)
	if err != nil {
		return 0
	}
	return uint16(v)
}
