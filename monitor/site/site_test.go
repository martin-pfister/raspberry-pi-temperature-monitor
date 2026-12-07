package site

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // Europe/Vienna must resolve in tests

	"github.com/martin-pfister/raspberry-pi-temperature-monitor/monitor/logstore"
)

func vienna(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Vienna")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestFormatTemp(t *testing.T) {
	if got, want := FormatTemp("de", 21.37), "21,4\u202f°C"; got != want {
		t.Errorf("de: got %q, want %q", got, want)
	}
	if got, want := FormatTemp("en", 21.37), "21.4\u202f°C"; got != want {
		t.Errorf("en: got %q, want %q", got, want)
	}
	if got, want := FormatTemp("de", -3.68), "-3,7\u202f°C"; got != want {
		t.Errorf("negative: got %q, want %q", got, want)
	}
}

func TestMakeHeader(t *testing.T) {
	loc := vienna(t)
	now := time.Date(2026, 12, 7, 18, 0, 0, 0, loc) // a Monday
	e := &logstore.Entry{Time: now, TempC: 21.6}

	h := MakeHeader("de", e, now, loc)
	if h.Value != "21,6\u202f°C" || h.Stamp != "Stand: Mo 7.12., 18:00 Uhr" || h.Note != "" {
		t.Errorf("de current: %+v", h)
	}
	h = MakeHeader("en", e, now, loc)
	if h.Value != "21.6\u202f°C" || h.Stamp != "As of Mon 7 Dec, 18:00" || h.Note != "" {
		t.Errorf("en current: %+v", h)
	}
	// older than 3 minutes: last value with its time, plus the note
	stale := &logstore.Entry{Time: now.Add(-4 * time.Minute), TempC: 21.6}
	h = MakeHeader("de", stale, now, loc)
	if h.Stamp != "Stand: Mo 7.12., 17:56 Uhr" || h.Note != "Sensor zurzeit nicht erreichbar." {
		t.Errorf("de stale: %+v", h)
	}
	// no reading at all
	h = MakeHeader("en", nil, now, loc)
	if h.Value != "–" || h.Stamp != "" || h.Note != "Sensor currently unreachable." {
		t.Errorf("en none: %+v", h)
	}
}

// The header shows the site's time zone, whatever zone the reading's
// timestamp carries (the container's local zone may differ from TZ).
func TestMakeHeaderUsesSiteZone(t *testing.T) {
	loc := vienna(t)
	at := time.Date(2026, 12, 7, 13, 15, 0, 0, time.UTC) // 14:15 in Vienna
	h := MakeHeader("de", &logstore.Entry{Time: at, TempC: 21}, at, loc)
	if h.Stamp != "Stand: Mo 7.12., 14:15 Uhr" {
		t.Errorf("got %q", h.Stamp)
	}
}

type chartData struct {
	Points [][]float64 `json:"points"`
	Days   [][]any     `json:"days"`
	XMin   float64     `json:"xMin"`
	XMax   float64     `json:"xMax"`
	YMin   float64     `json:"yMin"`
	YMax   float64     `json:"yMax"`
	TZ     string      `json:"tz"`
	Lang   string      `json:"lang"`
}

func chart(t *testing.T, entries []logstore.Entry, lang string, now time.Time) chartData {
	t.Helper()
	raw, err := Chart(entries, vienna(t), lang, now)
	if err != nil {
		t.Fatal(err)
	}
	var d chartData
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatalf("chart JSON does not parse: %v (%s)", err, raw)
	}
	return d
}

func TestChartPointsDaysWindow(t *testing.T) {
	loc := vienna(t)
	now := time.Date(2026, 12, 7, 14, 15, 0, 0, loc)
	d := chart(t, []logstore.Entry{
		{Time: now.Add(-8 * 24 * time.Hour), TempC: 10}, // outside the window
		{Time: now.Add(-48 * time.Hour), TempC: 20},
		{Time: now, TempC: 21.37},
	}, "de", now)
	if len(d.Points) != 2 || d.Points[1][1] != 21.37 {
		t.Fatalf("points = %v", d.Points)
	}
	if d.XMax-d.XMin != float64(7*24*time.Hour/time.Millisecond) {
		t.Fatalf("x window = %v, want 7 days", d.XMax-d.XMin)
	}
	if d.TZ != "Europe/Vienna" || d.Lang != "de" {
		t.Fatalf("tz/lang = %q/%q", d.TZ, d.Lang)
	}
	// 8 local days overlap a 7-day window that starts mid-day
	if len(d.Days) != 8 {
		t.Fatalf("got %d days, want 8", len(d.Days))
	}
	for _, day := range d.Days {
		start := time.UnixMilli(int64(day[0].(float64))).In(loc)
		end := time.UnixMilli(int64(day[1].(float64))).In(loc)
		if start.Hour() != 0 || start.Minute() != 0 || end.Sub(start) != 24*time.Hour {
			t.Fatalf("day not a local midnight-to-midnight span: %v – %v", start, end)
		}
	}
	last := d.Days[len(d.Days)-1]
	if last[2] != "Montag" || last[3] != "Mo" {
		t.Fatalf("last day = %v, want Montag/Mo", last)
	}
}

// Across a DST switch a local day is 23 or 25 hours long.
func TestChartDaysAcrossDST(t *testing.T) {
	loc := vienna(t)
	now := time.Date(2026, 10, 27, 12, 0, 0, 0, loc)
	d := chart(t, nil, "en", now)
	found := false
	for _, day := range d.Days {
		start := time.UnixMilli(int64(day[0].(float64))).In(loc)
		if start.Day() == 25 && start.Month() == time.October {
			found = true
			if span := day[1].(float64) - day[0].(float64); span != float64(25*time.Hour/time.Millisecond) {
				t.Fatalf("fall-back day lasts %v ms, want 25 h", span)
			}
			if day[2] != "Sunday" || day[3] != "Sun" {
				t.Fatalf("names = %v", day)
			}
		}
	}
	if !found {
		t.Fatal("2026-10-25 missing from the days")
	}
	if len(d.Points) != 0 {
		t.Fatalf("points = %v, want an empty list", d.Points)
	}
}

func TestChartYRange(t *testing.T) {
	loc := vienna(t)
	now := time.Date(2026, 12, 7, 14, 15, 0, 0, loc)
	at := func(v float64) []logstore.Entry { return []logstore.Entry{{Time: now, TempC: v}} }
	cases := []struct {
		temp   float64
		lo, hi float64
	}{
		{21.6, 0, 30}, // normal: fixed 0–30
		{0, 0, 30},    // on the edge stays
		{30, 0, 30},
		{-3.7, -5, 30}, // heating failed: widen to the next multiple of 5
		{-5, -5, 30},
		{31.2, 0, 35},
	}
	for _, c := range cases {
		d := chart(t, at(c.temp), "de", now)
		if d.YMin != c.lo || d.YMax != c.hi {
			t.Errorf("%v °C: range %v–%v, want %v–%v", c.temp, d.YMin, d.YMax, c.lo, c.hi)
		}
	}
}

// The page escapes all text and keeps the inlined JSON parseable in the
// <script type="application/json"> block.
func TestRenderPageEscapesAndEmbedsJSON(t *testing.T) {
	title := `A & B <"quote"> 'apostrophe'`
	var sb strings.Builder
	err := RenderPage(&sb, PageData{
		Title:  title,
		Lang:   "de",
		Header: Header{Value: "21,6\u202f°C", Stamp: "Stand: Mo 7.12., 18:00 Uhr", Note: "<b>x</b>"},
		JSON:   `{"points":[[1765126500000,21.37]],"note":"</script><script>alert(1)</script>"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	html := sb.String()
	if strings.Contains(html, `<"quote">`) || strings.Contains(html, "<b>x</b>") {
		t.Fatalf("unescaped text in page: %s", html)
	}
	if !strings.Contains(html, `<h1 class="title">`+EscapeString(title)+`</h1>`) {
		t.Fatalf("escaped title missing: %s", html)
	}
	if !strings.Contains(html, "Stand: Mo 7.12., 18:00 Uhr") || !strings.Contains(html, "21,6\u202f°C") {
		t.Fatalf("header missing: %s", html)
	}
	open := `<script id="chart-data" type="application/json">`
	start := strings.Index(html, open)
	if start < 0 {
		t.Fatalf("chart-data block missing: %s", html)
	}
	start += len(open)
	end := strings.Index(html[start:], `</script>`)
	var d map[string]any
	if err := json.Unmarshal([]byte(html[start:start+end]), &d); err != nil {
		t.Fatalf("embedded JSON does not parse: %v", err)
	}
	if d["note"] != "</script><script>alert(1)</script>" {
		t.Fatalf("JSON round trip changed the value: %v", d["note"])
	}
	if !strings.Contains(html, `lang="de"`) {
		t.Fatalf("lang attribute missing")
	}
}

// Without a note (sensor current) the warning paragraph is not rendered.
func TestRenderPageWithoutNote(t *testing.T) {
	var sb strings.Builder
	if err := RenderPage(&sb, PageData{Title: "T", Lang: "en", Header: Header{Value: "1.0\u202f°C", Stamp: "s"}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sb.String(), `class="note"`) {
		t.Fatal("note paragraph rendered without a note")
	}
}

func TestStaticServesVendoredUPlot(t *testing.T) {
	for _, f := range []string{"uplot.min.js", "uplot.min.css", "uplot.LICENSE", "app.js", "style.css"} {
		if _, err := webFS.ReadFile("web/static/" + f); err != nil {
			t.Fatalf("static file %s missing: %v", f, err)
		}
	}
}

// Static files are linked with the content version, so browsers pick up new
// CSS/JS right after an update; only versioned requests are cached long.
func TestStaticVersioning(t *testing.T) {
	if len(AssetVersion) != 12 {
		t.Fatalf("AssetVersion = %q", AssetVersion)
	}
	var sb strings.Builder
	if err := RenderPage(&sb, PageData{Title: "T", Lang: "de"}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"app.js", "style.css", "uplot.min.js", "uplot.min.css"} {
		if !strings.Contains(sb.String(), "/static/"+f+"?v="+AssetVersion+`"`) {
			t.Errorf("%s not linked with the asset version", f)
		}
	}
	h := Static()
	for _, c := range []struct{ url, cache string }{
		{"/static/app.js?v=" + AssetVersion, "public, max-age=31536000, immutable"},
		{"/static/app.js?v=old", "no-cache"},
		{"/static/app.js", "no-cache"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", c.url, nil))
		if rec.Code != 200 {
			t.Errorf("%s: status %d", c.url, rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != c.cache {
			t.Errorf("%s: Cache-Control %q, want %q", c.url, got, c.cache)
		}
	}
}
