package main

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/martin-pfister/raspberry-pi-temperature-monitor/monitor/site"
)

func TestAcceptsGzip(t *testing.T) {
	for _, c := range []struct {
		header string
		want   bool
	}{
		{"", false},
		{"gzip", true},
		{"gzip, deflate, br, zstd", true},
		{"br;q=1.0, gzip;q=0.8", true},
		{"GZIP", true},
		{"gzip;q=0", false},
		{"gzip; q=0.000", false},
		{"deflate, br", false},
		{"x-gzip", false},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Accept-Encoding", c.header)
		if got := acceptsGzip(r); got != c.want {
			t.Errorf("acceptsGzip(%q) = %v, want %v", c.header, got, c.want)
		}
	}
}

func get(h http.Handler, url string, hdr map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", url, nil)
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

// The static files are served compressed to clients that accept gzip, the
// decompressed body equals the plain one, and other clients get it plain.
func TestGzipStatic(t *testing.T) {
	h := withGzip(site.Static())
	url := "/static/uplot.min.js?v=" + site.AssetVersion

	plain := get(h, url, nil)
	if plain.Code != 200 || plain.Header().Get("Content-Encoding") != "" {
		t.Fatalf("plain: code %d, encoding %q", plain.Code, plain.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(plain.Header().Get("Vary"), "Accept-Encoding") {
		t.Errorf("plain: Vary = %q", plain.Header().Get("Vary"))
	}

	gz := get(h, url, map[string]string{"Accept-Encoding": "gzip, br"})
	if gz.Code != 200 || gz.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("gzip: code %d, encoding %q", gz.Code, gz.Header().Get("Content-Encoding"))
	}
	if gz.Header().Get("Content-Length") != "" || gz.Header().Get("Accept-Ranges") != "" {
		t.Errorf("gzip: stale Content-Length/Accept-Ranges: %v", gz.Header())
	}
	if ct := gz.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("gzip: Content-Type = %q", ct)
	}
	if !strings.Contains(gz.Header().Get("Cache-Control"), "immutable") {
		t.Errorf("gzip: Cache-Control = %q", gz.Header().Get("Cache-Control"))
	}
	if gz.Body.Len() >= plain.Body.Len()/2 {
		t.Errorf("gzip: %d bytes vs %d plain — not compressed?", gz.Body.Len(), plain.Body.Len())
	}
	zr, err := gzip.NewReader(gz.Body)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != plain.Body.String() {
		t.Error("decompressed body differs from the plain body")
	}

	// Range requests pass through uncompressed
	rg := get(h, url, map[string]string{"Accept-Encoding": "gzip", "Range": "bytes=0-9"})
	if rg.Code != http.StatusPartialContent || rg.Header().Get("Content-Encoding") != "" || rg.Body.Len() != 10 {
		t.Errorf("range: code %d, encoding %q, %d bytes", rg.Code, rg.Header().Get("Content-Encoding"), rg.Body.Len())
	}
}

// Bodyless responses stay bodyless; a handler that writes without
// WriteHeader still gets its content type sniffed from the plain bytes.
func TestGzipEdgeCases(t *testing.T) {
	notMod := withGzip(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotModified)
	}))
	rec := get(notMod, "/", map[string]string{"Accept-Encoding": "gzip"})
	if rec.Code != 304 || rec.Body.Len() != 0 || rec.Header().Get("Content-Encoding") != "" {
		t.Errorf("304: code %d, %d bytes, encoding %q", rec.Code, rec.Body.Len(), rec.Header().Get("Content-Encoding"))
	}

	sniff := withGzip(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "<!DOCTYPE html><html><body>hi</body></html>")
	}))
	rec = get(sniff, "/", map[string]string{"Accept-Encoding": "gzip"})
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("sniffed Content-Type = %q", ct)
	}
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Errorf("encoding = %q", rec.Header().Get("Content-Encoding"))
	}
}
