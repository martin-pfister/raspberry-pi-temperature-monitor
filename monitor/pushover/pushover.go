// Package pushover sends the daily status push via api.pushover.net using
// only the standard library. Credentials never appear in logs or errors.
package pushover

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	DefaultEndpoint = "https://api.pushover.net/1/messages.json"
	DefaultAttempts = 3
	attemptTimeout  = 15 * time.Second
	retryDelay      = 2 * time.Second
)

// Client posts status messages to the Pushover API, retrying on network
// errors and server-side (5xx) failures.
type Client struct {
	Token    string
	User     string
	Endpoint string // DefaultEndpoint; overridable for tests
	Attempts int    // DefaultAttempts
}

// Response is the API's JSON answer ({"status":1} on success).
type Response struct {
	Status  int      `json:"status"`
	Errors  []string `json:"errors"`
	Request string   `json:"request"`
}

// Send posts message (optionally attaching link to the notification).
func (c *Client) Send(message, link string) error {
	if c.Token == "" || c.User == "" {
		return fmt.Errorf("pushover not configured")
	}
	endpoint := c.Endpoint
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}
	attempts := c.Attempts
	if attempts <= 0 {
		attempts = DefaultAttempts
	}
	client := &http.Client{Timeout: attemptTimeout}

	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		if attempt > 1 {
			time.Sleep(retryDelay * time.Duration(attempt-1))
		}
		lastErr = c.post(client, endpoint, message, link)
		if lastErr == nil {
			return nil
		}
		var retryable *retryableError
		if !errorsAs(lastErr, &retryable) {
			return lastErr // permanent (bad credentials etc.)
		}
	}
	return fmt.Errorf("push failed after %d attempts: %w", attempts, lastErr)
}

// retryableError marks failures worth retrying (network, 5xx).
type retryableError struct{ err error }

func (e *retryableError) Error() string { return e.err.Error() }
func (e *retryableError) Unwrap() error { return e.err }

func errorsAs(err error, target **retryableError) bool {
	for err != nil {
		if e, ok := err.(*retryableError); ok {
			*target = e
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func (c *Client) post(client *http.Client, endpoint, message, link string) error {
	form := url.Values{}
	form.Set("token", c.Token)
	form.Set("user", c.User)
	form.Set("message", message)
	if link != "" {
		form.Set("url", link)
	}
	resp, err := client.PostForm(endpoint, form)
	if err != nil {
		return &retryableError{fmt.Errorf("network error: %w", err)}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return &retryableError{fmt.Errorf("reading response: %w", err)}
	}
	if resp.StatusCode >= 500 {
		return &retryableError{fmt.Errorf("server error %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))}
	}
	var api Response
	if err := json.Unmarshal(body, &api); err != nil {
		return fmt.Errorf("unexpected API response (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if resp.StatusCode != http.StatusOK || api.Status != 1 {
		return fmt.Errorf("API rejected the message (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}
