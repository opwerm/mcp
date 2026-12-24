// Package upstream is the client of a JSON API behind one token: what a server
// for a product with a REST API (NetBox, HomeBox) does with every call.
package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// maxErrorBody caps what is kept of a refusal: an HTML error page of a wrong
// proxy must not end up whole in a model's context.
const maxErrorBody = 512

// timeout bounds one request, body included, of the default HTTP client.
const timeout = 30 * time.Second

var defaultHTTP = &http.Client{Timeout: timeout}

// Client talks to one API with one credential.
type Client struct {
	// Base is the URL every path is appended to, for example
	// "https://netbox.example/api".
	Base string
	// Authorization is the whole header value, scheme included ("Token x",
	// "Bearer x"). Empty sends none.
	Authorization string
	// HTTP is the client to use; nil means one with a 30 s timeout.
	HTTP *http.Client
}

// StatusError is an answer outside 2xx. Error includes the start of the body:
// it often says which field was refused, so a tool may show it to the client.
// It can quote data, so tool.Reason logs the status alone.
type StatusError struct {
	Method, Path string
	Code         int
	Body         string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s %s: %d %s: %s", e.Method, e.Path, e.Code, http.StatusText(e.Code), e.Body)
}

// HTTPStatus is the status code.
func (e *StatusError) HTTPStatus() int { return e.Code }

// Do sends body (nil for none) as JSON and decodes the answer into out (nil
// to ignore it). An empty answer leaves out as it was: deletes and some writes
// send nothing. path starts with "/" and is escaped by the caller.
func (c Client) Do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	u := strings.TrimRight(c.Base, "/") + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var send io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode body: %w", err)
		}
		send = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, send)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Authorization != "" {
		req.Header.Set("Authorization", c.Authorization)
	}
	req.Header.Set("Accept", "application/json")
	h := c.HTTP
	if h == nil {
		h = defaultHTTP
	}
	resp, err := h.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		return &StatusError{Method: method, Path: path, Code: resp.StatusCode, Body: strings.TrimSpace(string(b))}
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s %s: decode: %w", method, path, err)
	}
	return nil
}
