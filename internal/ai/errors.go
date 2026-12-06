package ai

import (
	"errors"
	"fmt"
	"net/http"
	"time"
)

// Kind classifies provider errors for retry and doctor logic.
type Kind int

const (
	KindUnknown   Kind = iota
	KindTransport      // no HTTP response: DNS, refused, timeout, reset
	KindAuth           // 401/403 — bad or missing credentials
	KindRateLimit      // 429
	KindNotFound       // 404 — often a missing model, sometimes a wrong base_url
	KindClient         // other 4xx — request rejected; never retried
	KindServer         // 5xx
)

// APIError is a provider call failure. Status == 0 means no HTTP response
// was received (transport error); Err carries the underlying cause.
type APIError struct {
	Provider   string
	Op         string        // e.g. "chat.completions", "messages", "models"
	Status     int           // HTTP status; 0 = transport failure
	Message    string        // sanitized provider message, truncated
	RetryAfter time.Duration // parsed Retry-After hint, 0 when absent
	Err        error         // underlying transport error when Status == 0
}

func (e *APIError) Error() string {
	if e.Status == 0 {
		return fmt.Sprintf("%s %s: %v", e.Provider, e.Op, e.Err)
	}
	if e.Message != "" {
		return fmt.Sprintf("%s %s: HTTP %d: %s", e.Provider, e.Op, e.Status, e.Message)
	}
	return fmt.Sprintf("%s %s: HTTP %d", e.Provider, e.Op, e.Status)
}

func (e *APIError) Unwrap() error { return e.Err }

// KindOf classifies an error. Non-APIError values are KindUnknown.
func KindOf(err error) Kind {
	var ae *APIError
	if !errors.As(err, &ae) {
		return KindUnknown
	}
	return ae.Kind()
}

// Kind classifies the HTTP status (or transport failure).
func (e *APIError) Kind() Kind {
	if e.Status == 0 {
		return KindTransport
	}
	switch {
	case e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden:
		return KindAuth
	case e.Status == http.StatusTooManyRequests:
		return KindRateLimit
	case e.Status == http.StatusNotFound:
		return KindNotFound
	case e.Status >= 500:
		return KindServer
	case e.Status >= 400:
		return KindClient
	default:
		return KindUnknown
	}
}

// retryable reports whether the call is worth another attempt:
// 429/5xx and transport errors only — never other 4xx.
func (e *APIError) retryable() bool {
	switch e.Kind() {
	case KindRateLimit, KindServer, KindTransport:
		return true
	default:
		return false
	}
}

// ErrBudgetExceeded is returned when a per-scan LLM budget (call count or
// token total) is exhausted. Callers treat it as "skip remaining AI work",
// not a hard failure.
var ErrBudgetExceeded = errors.New("llm budget exceeded")
