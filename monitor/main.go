// temperature-monitor — one Go program (standard library only) that reads a
// TEMPer USB sensor via hidraw every minute, keeps the minute readings in
// RAM only, appends a 15-minute value to the log (fsynced line), serves the
// web page on :8080 and sends a daily Pushover status at 08:00 local time.
//
// Subcommands:
//
//	serve            (default) run the monitor
//	read [--raw] [--verbose]
//	                 read the sensor once and print the temperature
//	push             send one Pushover status push now
//
// Configuration comes from the environment (.env in the compose setup):
//
//	SITE_TITLE, WEBSITE_LANG (de|en), TZ, SENSOR_OFFSET,
//	PUSHOVER_TOKEN, PUSHOVER_USER, TUNNEL_URL
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // embedded zoneinfo: the runtime image needs no tzdata

	"github.com/martin-pfister/raspberry-pi-temperature-monitor/monitor/logstore"
	"github.com/martin-pfister/raspberry-pi-temperature-monitor/monitor/pushover"
	"github.com/martin-pfister/raspberry-pi-temperature-monitor/monitor/sched"
	"github.com/martin-pfister/raspberry-pi-temperature-monitor/monitor/site"
	"github.com/martin-pfister/raspberry-pi-temperature-monitor/monitor/temper"
)

// Config is the runtime configuration from the environment.
type Config struct {
	Title   string
	Lang    string
	Loc     *time.Location
	Offset  float64
	LogPath string
	Addr    string
	Push    *pushover.Client // nil when Pushover is not configured
}

func loadConfig() (Config, error) {
	loc, err := time.LoadLocation(envOr("TZ", "Europe/Vienna"))
	if err != nil {
		return Config{}, fmt.Errorf("invalid TZ: %w", err)
	}
	lang := envOr("WEBSITE_LANG", "de")
	if lang != "de" && lang != "en" {
		return Config{}, fmt.Errorf("invalid WEBSITE_LANG %q (use de or en)", lang)
	}
	offset := 0.0
	if s := os.Getenv("SENSOR_OFFSET"); s != "" {
		offset, err = strconv.ParseFloat(s, 64)
		if err != nil {
			return Config{}, fmt.Errorf("invalid SENSOR_OFFSET %q: %w", s, err)
		}
	}
	cfg := Config{
		Title:   envOr("SITE_TITLE", "Temperatur"),
		Lang:    lang,
		Loc:     loc,
		Offset:  offset,
		LogPath: envOr("LOG_FILE", "/data/temperature_log"),
		Addr:    envOr("LISTEN_ADDR", ":8080"),
	}
	if os.Getenv("PUSHOVER_TOKEN") != "" && os.Getenv("PUSHOVER_USER") != "" {
		cfg.Push = &pushover.Client{
			Token: os.Getenv("PUSHOVER_TOKEN"),
			User:  os.Getenv("PUSHOVER_USER"),
		}
	}
	return cfg, nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// reading is one minute's sensor sample (RAM only).
type reading struct {
	At       time.Time
	RawC     float64
	Firmware string
	Node     string
}

// app holds the shared state of the serve command.
type app struct {
	cfg   Config
	store *logstore.Store

	mu          sync.Mutex
	latest      reading
	up          bool      // sensor seen working since the last state change
	lastFailLog time.Time // rate-limits "still unreachable" log lines
}

func main() {
	log.SetFlags(log.LstdFlags)
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "serve":
		err = cmdServe()
	case "read":
		err = cmdRead(args)
	case "push":
		err = cmdPush()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\nusage: temperature-monitor [serve|read [--raw] [--verbose]|push]\n", cmd)
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

// ---------------------------------------------------------------- serve ----

func cmdServe() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	store, err := logstore.Load(cfg.LogPath, cfg.Loc, 8*24*time.Hour)
	if err != nil {
		return err
	}
	defer store.Close()
	a := &app{cfg: cfg, store: store}

	log.Printf("starting: title=%q lang=%s tz=%s offset=%.2f log=%s addr=%s",
		cfg.Title, cfg.Lang, cfg.Loc.String(), cfg.Offset, cfg.LogPath, cfg.Addr)
	if cfg.Push == nil {
		log.Printf("Pushover disabled: PUSHOVER_TOKEN/PUSHOVER_USER not set")
	} else {
		log.Printf("Pushover enabled (daily status push at 08:00 local)")
	}
	log.Printf("loaded %d log entries from the last days", len(store.Entries()))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go minuteLoop(ctx, a)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", a.index)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintln(w, "ok")
	})
	mux.Handle("GET /static/", site.Static())
	server := &http.Server{
		Addr:              cfg.Addr,
		Handler:           securityHeaders(withGzip(mux)),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	errCh := make(chan error, 1)
	go func() { errCh <- server.ListenAndServe() }()

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			stop()
			return err
		}
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdownCtx)
	return nil
}

// securityHeaders adds the headers every response gets. The CSP is also in
// the page's <meta>; the header form covers the static files as well.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// readSensor reads the first supported sensor once. minute is the minute the
// reading belongs to (the minute loop's tick, not the moment the read ends).
func readSensor(minute time.Time) (reading, error) {
	devices, err := temper.FindDevices("/sys", "/dev")
	if err != nil {
		return reading{}, err
	}
	if len(devices) == 0 {
		return reading{}, errors.New("no supported TEMPer sensor found")
	}
	dev := devices[0]
	res, err := temper.Read(dev.Node, temper.Options{})
	if err != nil {
		return reading{}, fmt.Errorf("%s (%s): %w", dev.Name, dev.Node, err)
	}
	return reading{At: minute, RawC: res.TempC, Firmware: res.Firmware, Node: dev.Node}, nil
}

func (a *app) calibrated(r reading) float64 {
	return r.RawC + a.cfg.Offset
}

// record stores a minute reading in RAM (only) and logs sensor state changes.
func (a *app) record(r reading, err error) {
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil {
		if a.up {
			log.Printf("sensor unreachable: %v", err)
			a.up = false
			a.lastFailLog = now
		} else if a.lastFailLog.IsZero() || now.Sub(a.lastFailLog) >= time.Hour {
			log.Printf("sensor still unreachable: %v", err)
			a.lastFailLog = now
		}
		return
	}
	if !a.up {
		log.Printf("sensor OK: %s firmware=%s raw=%.2f", r.Node, r.Firmware, r.RawC)
	}
	a.up = true
	a.latest = r
}

func (a *app) latestReading() reading {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.latest
}

// minuteLoop is the program's only scheduler. It wakes at every whole
// minute, reads the sensor, and then — with that fresh reading — writes the
// 15-minute log line and sends the 08:00 push when the minute calls for it.
// Doing everything in one loop means the sensor is never read twice at the
// same moment and the slot write never races the read.
func minuteLoop(ctx context.Context, a *app) {
	// first reading right away, so the page has a value after a restart;
	// it is not a scheduled minute (no slot write, no push)
	first := time.Now().Truncate(time.Minute)
	a.record(readSensor(first))
	for {
		next := time.Now().Truncate(time.Minute).Add(time.Minute)
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		// The wall clock decides which minute this is: rounding absorbs the
		// few ms the timer fires late, and after a clock step (the Pi has no
		// RTC; NTP may jump the clock at boot) it follows the new time.
		minute := time.Now().Round(time.Minute)
		a.record(readSensor(minute))
		if sched.IsSlot(minute) {
			a.logSlot(minute)
		}
		if a.cfg.Push != nil && sched.IsDaily(minute, 8, 0, a.cfg.Loc) {
			// network retries must not delay the next minute's reading
			go a.sendDailyPush(minute)
		}
	}
}

// selectForSlot picks the reading for a log slot (or a push): that minute's
// reading, or — when that read failed — the latest reading of the 5 minutes
// before. Nothing is available otherwise.
func selectForSlot(latest reading, slot time.Time) (reading, bool) {
	if latest.At.IsZero() || latest.At.After(slot) || slot.Sub(latest.At) >= 5*time.Minute {
		return reading{}, false
	}
	return latest, true
}

func (a *app) logSlot(slot time.Time) {
	label := slot.In(a.cfg.Loc).Format("15:04")
	sel, ok := selectForSlot(a.latestReading(), slot)
	if !ok {
		log.Printf("slot %s: no valid reading in the last 5 minutes — nothing logged", label)
		return
	}
	temp := a.calibrated(sel)
	// Append refuses to write a slot that is not after the last logged
	// entry (clock behind the log, or the same slot twice)
	if err := a.store.Append(slot, temp); err != nil {
		log.Printf("slot %s: %v", label, err)
		return
	}
	log.Printf("slot %s: logged %.2f°C (reading from %s)", label, temp, sel.At.In(a.cfg.Loc).Format("15:04"))
}

// sendDailyPush sends the 08:00 status with the reading the minute loop has
// just taken — no extra sensor read.
func (a *app) sendDailyPush(minute time.Time) {
	var message string
	if sel, ok := selectForSlot(a.latestReading(), minute); ok {
		message = PushMessage(a.cfg.Lang, a.calibrated(sel), nil)
	} else {
		message = PushMessage(a.cfg.Lang, 0, errors.New("no reading"))
	}
	if err := a.cfg.Push.Send(message, os.Getenv("TUNNEL_URL")); err != nil {
		log.Printf("Pushover push failed: %v", err)
		return
	}
	log.Printf("Pushover push sent: %s", message)
}

// PushMessage builds the push text (same texts as the old send_status.sh).
// tempC is the calibrated temperature (raw + SENSOR_OFFSET).
func PushMessage(lang string, tempC float64, readErr error) string {
	if readErr != nil {
		if lang == "en" {
			return "Sensor unreachable!"
		}
		return "Sensor nicht erreichbar!"
	}
	temp := fmt.Sprintf("%.2f", tempC)
	if lang == "en" {
		return "Current temperature: " + temp + "°C"
	}
	return "Aktuelle Temperatur: " + temp + "°C"
}

// ----------------------------------------------------------------- read ----

func cmdRead(args []string) error {
	fs := flag.NewFlagSet("read", flag.ExitOnError)
	raw := fs.Bool("raw", false, "print the uncalibrated raw value")
	verbose := fs.Bool("verbose", false, "also print firmware, hex data and hidraw node (stderr)")
	fs.Parse(args)

	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	devices, err := temper.FindDevices("/sys", "/dev")
	if err != nil {
		return err
	}
	if len(devices) == 0 {
		return errors.New("no supported TEMPer sensor found")
	}
	dev := devices[0]
	res, err := temper.Read(dev.Node, temper.Options{})
	if *verbose {
		fmt.Fprintf(os.Stderr, "hidraw node: %s\n", dev.Node)
		fmt.Fprintf(os.Stderr, "usb device: %s (%04x:%04x %s)\n", dev.SysPath, dev.Vendor, dev.Product, dev.Name)
	}
	if err != nil {
		if *verbose && res.Firmware != "" {
			fmt.Fprintf(os.Stderr, "firmware: %s\n", res.Firmware)
		}
		return err
	}
	if *verbose {
		fmt.Fprintf(os.Stderr, "firmware: %s\n", res.Firmware)
		fmt.Fprintf(os.Stderr, "data hex: %s\n", res.RawHex)
	}
	if *raw {
		fmt.Printf("%.2f\n", res.TempC)
		return nil
	}
	fmt.Printf("%.2f\n", res.TempC+cfg.Offset)
	return nil
}

// ----------------------------------------------------------------- push ----

func cmdPush() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if cfg.Push == nil {
		log.Printf("PUSHOVER_TOKEN/PUSHOVER_USER not set — push disabled")
		return nil
	}
	r, err := readSensor(time.Now())
	var message string
	if err != nil {
		message = PushMessage(cfg.Lang, 0, err)
	} else {
		message = PushMessage(cfg.Lang, r.RawC+cfg.Offset, nil)
	}
	if err := cfg.Push.Send(message, os.Getenv("TUNNEL_URL")); err != nil {
		return err
	}
	log.Printf("Pushover push sent: %s", message)
	return nil
}

// ------------------------------------------------------------------ web ----

// index renders the page per request: top line server-side, chart client-
// side from inlined JSON. No auto-refresh, no access logging.
func (a *app) index(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	latest := a.latestReading()
	entries := a.store.Entries()

	var newest *logstore.Entry
	if !latest.At.IsZero() {
		n := logstore.Entry{Time: latest.At, TempC: a.calibrated(latest)}
		newest = &n
	}
	var chartBytes []byte
	if len(entries) > 0 {
		var err error
		chartBytes, err = site.Chart(entries, a.cfg.Loc, a.cfg.Lang, now)
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	err := site.RenderPage(w, site.PageData{
		Title:  a.cfg.Title,
		Lang:   a.cfg.Lang,
		Header: site.MakeHeader(a.cfg.Lang, newest, now, a.cfg.Loc),
		JSON:   string(chartBytes),
	})
	if err != nil {
		log.Printf("render failed: %v", err)
	}
}
