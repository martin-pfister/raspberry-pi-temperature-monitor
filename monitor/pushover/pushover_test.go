package pushover

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

func fakeServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, *Client) {
	t.Helper()
	srv := httptest.NewServer(handler)
	c := &Client{Token: "test-token", User: "test-user", Endpoint: srv.URL}
	t.Cleanup(srv.Close)
	return srv, c
}

func TestSendSuccess(t *testing.T) {
	var gotForm url.Values
	srv, c := fakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		gotForm = r.PostForm
		w.Write([]byte(`{"status":1,"request":"abc"}`))
	})
	_ = srv
	if err := c.Send("Aktuelle Temperatur: 21.37°C", "https://example.invalid/"); err != nil {
		t.Fatalf("send: %v", err)
	}
	if gotForm.Get("message") != "Aktuelle Temperatur: 21.37°C" {
		t.Fatalf("message = %q", gotForm.Get("message"))
	}
	if gotForm.Get("url") != "https://example.invalid/" {
		t.Fatalf("url = %q", gotForm.Get("url"))
	}
	if gotForm.Get("token") != "test-token" || gotForm.Get("user") != "test-user" {
		t.Fatalf("credentials missing: %v", gotForm)
	}
}

func TestSendWithoutURL(t *testing.T) {
	var hasURL bool
	_, c := fakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		_, hasURL = r.PostForm["url"]
		w.Write([]byte(`{"status":1}`))
	})
	if err := c.Send("Current temperature: 21.37°C", ""); err != nil {
		t.Fatalf("send: %v", err)
	}
	if hasURL {
		t.Fatal("url must not be sent when empty")
	}
}

// Network errors are retried; the push goes through on a later attempt.
func TestSendRetriesOnNetworkError(t *testing.T) {
	var attempts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&attempts, 1) < 3 {
			// simulate a broken connection
			hj := w.(http.Hijacker)
			conn, _, _ := hj.Hijack()
			conn.Close()
			return
		}
		w.Write([]byte(`{"status":1}`))
	}))
	c := &Client{Token: "t", User: "u", Endpoint: srv.URL}
	t.Cleanup(srv.Close)
	if err := c.Send("hi", ""); err != nil {
		t.Fatalf("send after retries: %v", err)
	}
	if atomic.LoadInt32(&attempts) != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
}

// 5xx answers are retried too.
func TestSendRetriesOnServerError(t *testing.T) {
	var attempts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&attempts, 1) < 2 {
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"status":0}`))
			return
		}
		w.Write([]byte(`{"status":1}`))
	}))
	c := &Client{Token: "t", User: "u", Endpoint: srv.URL}
	t.Cleanup(srv.Close)
	if err := c.Send("hi", ""); err != nil {
		t.Fatalf("send after retries: %v", err)
	}
}

// Bad credentials are not retried (permanent failure) and the API error is
// reported. The response never contains the credentials.
func TestSendBadCredentialsNoRetry(t *testing.T) {
	var attempts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&attempts, 1)
		w.Write([]byte(`{"status":0,"errors":["user \"invalid\""]}`))
	}))
	c := &Client{Token: "t", User: "u", Endpoint: srv.URL}
	t.Cleanup(srv.Close)
	err := c.Send("hi", "")
	if err == nil {
		t.Fatal("expected an error")
	}
	if atomic.LoadInt32(&attempts) != 1 {
		t.Fatalf("attempts = %d, want 1 (no retry on permanent failure)", attempts)
	}
	if got := err.Error(); got == "" {
		t.Fatal("error message is empty")
	}
}

func TestSendUnconfigured(t *testing.T) {
	c := &Client{}
	if err := c.Send("hi", ""); err == nil {
		t.Fatal("expected an error without credentials")
	}
}

func TestSendGivesUpAfterAttempts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	c := &Client{Token: "t", User: "u", Endpoint: srv.URL, Attempts: 2}
	t.Cleanup(srv.Close)
	err := c.Send("hi", "")
	if err == nil {
		t.Fatal("expected an error after exhausting retries")
	}
}
