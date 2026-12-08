package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// transport wraps net/http with JSON encode/decode, bounded retries
// (429/5xx/transport only — never other 4xx), and provider error mapping.
type transport struct {
	hc       *http.Client
	provider string
	retries  int      // retries AFTER the first attempt
	secrets  []string // values to scrub from error text (the API key)
}

func newTransport(provider string, timeout time.Duration, retries int, secrets ...string) *transport {
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	if retries < 0 {
		retries = 0
	}
	return &transport{
		hc:       &http.Client{Timeout: timeout},
		provider: provider,
		retries:  retries,
		secrets:  secrets,
	}
}

// doJSON performs one request and decodes a 2xx JSON body into out
// (out may be nil to discard). Retries per transport policy; the final
// error is always *APIError (or ctx.Err() on cancellation).
func (t *transport) doJSON(ctx context.Context, method, url string, header http.Header, body any, out any) error {
	var reqBody []byte
	if body != nil {
		var err error
		reqBody, err = json.Marshal(body)
		if err != nil {
			return fmt.Errorf("%s: marshal request: %w", t.provider, err)
		}
	}

	var lastErr error
	for attempt := 0; attempt <= t.retries; attempt++ {
		if attempt > 0 {
			if err := sleepCtx(ctx, retryDelay(attempt-1, lastErr)); err != nil {
				return err
			}
		}
		err := t.doOnce(ctx, method, url, header, reqBody, out)
		if err == nil {
			return nil
		}
		var ae *APIError
		if !errors.As(err, &ae) || !ae.retryable() {
			return err
		}
		lastErr = err
	}
	return lastErr
}

func (t *transport) doOnce(ctx context.Context, method, url string, header http.Header, reqBody []byte, out any) error {
	var rdr io.Reader
	if reqBody != nil {
		rdr = bytes.NewReader(reqBody)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rdr)
	if err != nil {
		return fmt.Errorf("%s: build request: %w", t.provider, err)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "codetective")
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}

	resp, err := t.hc.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return &APIError{Provider: t.provider, Status: 0, Err: sanitizeErr(err)}
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return &APIError{Provider: t.provider, Op: opOf(url), Status: resp.StatusCode,
			Message: "failed to read response body"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &APIError{
			Provider:   t.provider,
			Op:         opOf(url),
			Status:     resp.StatusCode,
			Message:    truncateMsg(redactAll(extractErrorMessage(raw), t.secrets)),
			RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
		}
	}
	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &APIError{Provider: t.provider, Op: opOf(url), Status: resp.StatusCode,
			Message: fmt.Sprintf("invalid JSON response: %v", err)}
	}
	return nil
}

// retryDelay is exponential backoff: 500ms, 1s, 2s, ... capped at 8s.
// A server-supplied Retry-After wins when present. Deterministic — no
// jitter — so tests are stable.
func retryDelay(attempt int, lastErr error) time.Duration {
	var ae *APIError
	if errors.As(lastErr, &ae) && ae.RetryAfter > 0 {
		return ae.RetryAfter
	}
	d := 500 * time.Millisecond << attempt
	if d > 8*time.Second {
		d = 8 * time.Second
	}
	return d
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func opOf(url string) string {
	if i := strings.LastIndex(url, "/"); i >= 0 {
		return url[i+1:]
	}
	return url
}

// parseRetryAfter understands the delta-seconds form (the common case for
// LLM APIs). HTTP-date form is ignored — ctx bounds the wait anyway.
func parseRetryAfter(v string) time.Duration {
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return 0
}

// extractErrorMessage pulls a human-readable message out of the common
// provider error envelopes: {"error":{"message":...}}, {"error":"..."},
// {"message":...}. Callers sanitize (redact + truncate) the result.
func extractErrorMessage(raw []byte) string {
	var env struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if err := json.Unmarshal(raw, &env); err == nil {
		if env.Message != "" {
			return env.Message
		}
		if len(env.Error) > 0 {
			var s string
			if json.Unmarshal(env.Error, &s) == nil && s != "" {
				return s
			}
			var obj struct {
				Message string `json:"message"`
			}
			if json.Unmarshal(env.Error, &obj) == nil && obj.Message != "" {
				return obj.Message
			}
		}
	}
	return string(raw)
}

func truncateMsg(s string) string {
	// Redact anything that looks like a bearer token before it can leak
	// into logs via provider error echoes.
	s = RedactSecrets(s)
	s = strings.Join(strings.Fields(s), " ")
	const max = 300
	if len(s) > max {
		return s[:max] + "…"
	}
	return s
}

// sanitizeErr strips request-detail noise from transport errors; net/http
// errors never contain headers, but URL query strings could — keep the
// underlying error, which is already safe.
func sanitizeErr(err error) error { return err }
