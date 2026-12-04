// Package shnsdk — transport.go: HTTP transport helpers (JSON POST, bounded body
// decode, status-error typing, a timeout client) shared by the gateway engine and
// the network's services. Envelope codecs live in
// wire.go (EncodeEnvelope/DecodeEnvelope); envelope crypto in envelope.go (Seal/Open).
package shnsdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/SmartHealthNetwork/shn-sdk/internal/signedsend"
)

// StatusError is returned when the server responds with a non-2xx status (by
// PostRaw, and transitively PostJSON), so callers can distinguish a DENIAL
// (e.g. a 403 authorization/consent refusal) from a transport failure (a Do
// error, which is a plain wrapped error). Code is the HTTP status; Body is the
// (truncated) response body.
type StatusError struct {
	Code int
	Body string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("shnsdk: non-2xx response %d: %s", e.Code, e.Body)
}

// DecodeJSONBody reads at most MaxRequestBytes from r.Body and unmarshals the
// first JSON value into dst. On overflow it returns tooLarge=true and a non-nil
// error; callers should map that to 413. Returns (tooLarge bool, err error).
func DecodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) (tooLarge bool, err error) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBytes)
	if decErr := json.NewDecoder(r.Body).Decode(dst); decErr != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(decErr, &maxBytesErr) {
			return true, decErr
		}
		return false, decErr
	}
	return false, nil
}

// NewClient returns an *http.Client with a 30-second request timeout. Use this
// instead of http.DefaultClient when constructing wired services so that a
// misbehaving downstream cannot hold a goroutine forever.
func NewClient() *http.Client {
	return &http.Client{Timeout: 30 * time.Second}
}

// PostRaw POSTs the EXACT bytes raw to url (no marshalling), applying headers plus
// Content-Type: application/json. If out is non-nil and the response is 2xx, the body
// is unmarshalled into out. Non-2xx → *StatusError, a 3xx included: it follows no
// redirect, whatever client it is given, so a header it sends (an assertion among
// them) goes only to url. An answer over MaxResponseBytes, whatever its status, fails
// as too large (an error that unwraps to *http.MaxBytesError), never read cut short.
// Use this (not PostJSON) whenever
// the request body is bound to a signature: the bytes hashed by the caller MUST equal
// the bytes sent, and PostJSON re-marshals internally.
func PostRaw(ctx context.Context, client *http.Client, url string, raw []byte, out any, headers map[string]string) error {
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("shnsdk: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := signedsend.Do(client, req, headers)
	if err != nil {
		return fmt.Errorf("shnsdk: do request: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := readAnswer(resp.Body, MaxResponseBytes, "an answer may be")
	if err != nil {
		return fmt.Errorf("shnsdk: read response body: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &StatusError{Code: resp.StatusCode, Body: string(respBody)}
	}
	if out != nil {
		if err := json.Unmarshal(respBody, out); err != nil {
			return fmt.Errorf("shnsdk: unmarshal response body: %w", err)
		}
	}
	return nil
}

// PostJSON marshals body to JSON, POSTs it to url using client (falling back to
// http.DefaultClient), applies the given headers plus Content-Type:
// application/json. If out is non-nil and the response is 2xx, the response body
// is unmarshalled into out. A non-2xx status causes an error carrying the status
// code and response body text. It follows no redirect, as PostRaw.
func PostJSON(ctx context.Context, client *http.Client, url string, body any, out any, headers map[string]string) error {
	encoded, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("shnsdk: marshal request body: %w", err)
	}
	return PostRaw(ctx, client, url, encoded, out, headers)
}
