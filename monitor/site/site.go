// Package site renders the temperature page: a card with the current value
// (rendered server-side) and the 7-day chart, drawn client-side with the
// vendored, pinned uPlot (MIT) from JSON data inlined in the page.
package site

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	htemplate "html/template"
	"io"
	"io/fs"
	"math"
	"net/http"
	"strings"
	ttemplate "text/template"
	"time"

	"github.com/martin-pfister/raspberry-pi-temperature-monitor/monitor/logstore"
)

//go:embed web
var webFS embed.FS

var pageTmpl = ttemplate.Must(ttemplate.ParseFS(webFS, "web/index.tmpl.html"))

// AssetVersion is a hash of all static files. The page links them as
// /static/<file>?v=<AssetVersion>, so a browser fetches new CSS/JS right
// after an update instead of using its cached copy; files requested with
// the current version may then be cached for a long time.
var AssetVersion = assetVersion()

func assetVersion() string {
	h := sha256.New()
	err := fs.WalkDir(webFS, "web/static", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := webFS.ReadFile(path)
		if err != nil {
			return err
		}
		h.Write([]byte(path))
		h.Write(b)
		return nil
	})
	if err != nil {
		panic(err) // embedded FS layout is fixed at build time
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// PageData is everything the page needs. All strings are escaped when
// rendered (the template is a plain text/template so the inlined JSON block
// stays byte-exact); JSON is embedded in a non-executable
// <script type="application/json"> block, read by /static/app.js.
type PageData struct {
	Title  string
	Lang   string // "de" or "en"
	Header Header
	JSON   string // chart data (Chart)
}

// Header is the card's top part: the big value, when it was measured, and a
// note when the sensor is not delivering.
type Header struct {
	Value string // e.g. "21,6 °C", or "–" when there is no reading
	Stamp string // e.g. "Stand: Mo 7.12., 18:00 Uhr"; empty without reading
	Note  string // e.g. "Sensor zurzeit nicht erreichbar."; empty when current
}

// renderData is the escaped view handed to the template.
type renderData struct {
	Title, Lang, Value, Stamp, Note string // pre-escaped
	JSON                            string // raw JSON, < escaped as \u003c
	V                               string // AssetVersion (hex, safe as is)
}

// RenderPage writes the HTML page.
func RenderPage(w io.Writer, d PageData) error {
	// JSON inside the block: "<" would allow "</script" to break out of the
	// element — escape it the JSON-legal way so app.js still parses it.
	jsonData := strings.ReplaceAll(d.JSON, "<", "\\u003c")
	return pageTmpl.Execute(w, renderData{
		Title: EscapeString(d.Title),
		Lang:  EscapeString(d.Lang),
		Value: EscapeString(d.Header.Value),
		Stamp: EscapeString(d.Header.Stamp),
		Note:  EscapeString(d.Header.Note),
		JSON:  jsonData,
		V:     AssetVersion,
	})
}

// Static serves the vendored assets under web/static at /static/.
func Static() http.Handler {
	sub, err := fs.Sub(webFS, "web/static")
	if err != nil {
		panic(err) // embedded FS layout is fixed at build time
	}
	h := http.StripPrefix("/static/", http.FileServer(http.FS(sub)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("v") == AssetVersion {
			// the URL changes with the content: safe to keep for a year
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		h.ServeHTTP(w, r)
	})
}

var (
	longDays = map[string][]string{
		"de": {"Sonntag", "Montag", "Dienstag", "Mittwoch", "Donnerstag", "Freitag", "Samstag"},
		"en": {"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"},
	}
	shortDays = map[string][]string{
		"de": {"So", "Mo", "Di", "Mi", "Do", "Fr", "Sa"},
		"en": {"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"},
	}
	enMonths = []string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}
)

// staleAfter: a newest reading older than this means the sensor is not
// delivering (it is read every minute).
const staleAfter = 3 * time.Minute

// FormatTemp renders a temperature with one decimal in the page language:
// "21,6 °C" (de) or "21.6 °C" (en), with a narrow no-break space.
func FormatTemp(lang string, c float64) string {
	s := fmt.Sprintf("%.1f", c)
	if lang != "en" {
		s = strings.Replace(s, ".", ",", 1)
	}
	return s + "\u202f°C"
}

// stamp renders "Stand: Mo 7.12., 18:00 Uhr" / "As of Mon 7 Dec, 18:00" in
// loc — with the date, so a page left open since yesterday says so.
func stamp(lang string, t time.Time, loc *time.Location) string {
	l := t.In(loc)
	if lang == "en" {
		return fmt.Sprintf("As of %s %d %s, %s", shortDays["en"][l.Weekday()], l.Day(), enMonths[l.Month()-1], l.Format("15:04"))
	}
	return fmt.Sprintf("Stand: %s %d.%d., %s Uhr", shortDays["de"][l.Weekday()], l.Day(), int(l.Month()), l.Format("15:04"))
}

// MakeHeader builds the card header from the newest minute reading (nil when
// there is none). Times are shown in loc (the site's time zone).
func MakeHeader(lang string, newest *logstore.Entry, now time.Time, loc *time.Location) Header {
	unreachable := "Sensor zurzeit nicht erreichbar."
	if lang == "en" {
		unreachable = "Sensor currently unreachable."
	}
	if newest == nil {
		return Header{Value: "–", Note: unreachable}
	}
	h := Header{Value: FormatTemp(lang, newest.TempC), Stamp: stamp(lang, newest.Time, loc)}
	if now.Sub(newest.Time) > staleAfter {
		h.Note = unreachable
	}
	return h
}

// chartJSON is inlined into the page as JSON.
type chartJSON struct {
	Points [][]float64 `json:"points"` // [unixMillis, °C]
	Days   [][]any     `json:"days"`   // [startMillis, endMillis, long name, short name]
	XMin   float64     `json:"xMin"`
	XMax   float64     `json:"xMax"`
	YMin   float64     `json:"yMin"`
	YMax   float64     `json:"yMax"`
	TZ     string      `json:"tz"`
	Lang   string      `json:"lang"`
}

// Chart builds the 7-day chart data: the 15-min log values of the last
// window (≤672 points), the local days overlapping the window (for the
// shaded bands and the weekday labels), the fixed x window [now-7d, now] and
// the y range: 0–30 °C, widened to the next multiple of 5 only when values
// fall outside.
func Chart(entries []logstore.Entry, loc *time.Location, lang string, now time.Time) ([]byte, error) {
	if _, ok := longDays[lang]; !ok {
		lang = "en"
	}
	cutoff := now.Add(-7 * 24 * time.Hour)
	d := chartJSON{
		XMin: float64(cutoff.UnixMilli()), XMax: float64(now.UnixMilli()),
		YMin: 0, YMax: 30, TZ: loc.String(), Lang: lang,
		Points: [][]float64{}, Days: [][]any{},
	}
	for _, e := range entries {
		if e.Time.Before(cutoff) || e.Time.After(now) {
			continue
		}
		d.Points = append(d.Points, []float64{float64(e.Time.UnixMilli()), e.TempC})
		if lo := floor5(e.TempC); lo < d.YMin {
			d.YMin = lo
		}
		if hi := ceil5(e.TempC); hi > d.YMax {
			d.YMax = hi
		}
	}
	first := cutoff.In(loc)
	day := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, loc)
	for day.Before(now) {
		next := time.Date(day.Year(), day.Month(), day.Day()+1, 0, 0, 0, 0, loc)
		d.Days = append(d.Days, []any{
			float64(day.UnixMilli()), float64(next.UnixMilli()),
			longDays[lang][day.Weekday()], shortDays[lang][day.Weekday()],
		})
		day = next
	}
	buf := &bytes.Buffer{}
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(d); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func floor5(v float64) float64 { return 5 * math.Floor(v/5) }
func ceil5(v float64) float64  { return 5 * math.Ceil(v/5) }

// EscapeString escapes a plain string for embedding into HTML — used for
// the page's text nodes and by tests.
func EscapeString(s string) string {
	return htemplate.HTMLEscapeString(s)
}
