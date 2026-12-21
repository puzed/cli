// Package apiclient is the CLI's HTTP client for the Puzed Platform API. The typed operations are generated
// from openapi.json into zz_generated.go; this file holds the transport they share and
// the error types the CLI maps to exit codes.
package apiclient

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
)

// Client calls one Puzed Platform installation with one bearer credential.
type Client struct {
	// BaseURL is the installation's address without /api/v1, e.g. https://puzed.example.com.
	BaseURL string
	// Token is the API key, sent as a bearer credential and never logged.
	Token     string
	HTTP      *http.Client
	UserAgent string
}

// APIError is a response with a non-2xx status.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	switch {
	case e.Code != "" && e.Message != "":
		return fmt.Sprintf("%s: %s (HTTP %d)", e.Code, e.Message, e.Status)
	case e.Message != "":
		return fmt.Sprintf("%s (HTTP %d)", e.Message, e.Status)
	case e.Code != "":
		return fmt.Sprintf("%s (HTTP %d)", e.Code, e.Status)
	}
	return fmt.Sprintf("HTTP %d %s", e.Status, http.StatusText(e.Status))
}

// AuthFailure reports a credential or permission refusal (401 or 403).
func (e *APIError) AuthFailure() bool {
	return e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden
}

// UnreachableError is a request that never got an HTTP response: DNS, connect, TLS, or a broken
// connection.
type UnreachableError struct {
	URL string
	Err error
}

func (e *UnreachableError) Error() string {
	return fmt.Sprintf("cannot reach %s: %v", e.URL, e.Err)
}

func (e *UnreachableError) Unwrap() error { return e.Err }

// NormalizeBaseURL trims whitespace, trailing slashes and a trailing /api/v1, and checks the URL is
// absolute http(s).
func NormalizeBaseURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	trimmed = strings.TrimSuffix(trimmed, "/api/v1")
	trimmed = strings.TrimRight(trimmed, "/")
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", fmt.Errorf("the API URL must be an absolute http(s) URL, got %q", raw)
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("the API URL must not have a query or fragment, got %q", raw)
	}
	return trimmed, nil
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

// Request sends a request to BaseURL+path and returns the response, whatever its status. A
// transport failure is an *UnreachableError.
func (c *Client) Request(ctx context.Context, method string, path string, query url.Values, contentType string, body io.Reader) (*http.Response, error) {
	target := c.BaseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &UnreachableError{URL: c.BaseURL, Err: unwrapURLError(err)}
	}
	return resp, nil
}

func unwrapURLError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

// Do sends in (JSON, when not nil) and decodes a 2xx JSON response into out (when not nil). A
// non-2xx response is an *APIError.
func (c *Client) Do(ctx context.Context, method string, path string, query url.Values, in any, out any) error {
	var body io.Reader
	contentType := ""
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, contentType = bytes.NewReader(raw), "application/json"
	}
	resp, err := c.Request(ctx, method, path, query, contentType, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return ErrorFromResponse(resp)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("%s %s: decoding the response: %w", method, path, err)
	}
	return nil
}

// ErrorFromResponse reads a failed response's body into an *APIError. It understands the API's
// {code, message} errors, huma's problem documents and Kubernetes Status objects (from the proxy
// and the cluster).
func ErrorFromResponse(resp *http.Response) *APIError {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return ParseError(resp.StatusCode, raw)
}

// ParseError builds an *APIError from a status and body.
func ParseError(status int, raw []byte) *APIError {
	out := &APIError{Status: status}
	var body struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Title   string `json:"title"`
		Detail  string `json:"detail"`
		Kind    string `json:"kind"`
		Reason  string `json:"reason"`
		Details struct {
			Causes []struct {
				Reason  string `json:"reason"`
				Message string `json:"message"`
			} `json:"causes"`
		} `json:"details"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		text := strings.TrimSpace(string(raw))
		if len(text) > 200 {
			text = text[:200] + "..."
		}
		out.Message = text
		return out
	}
	if body.Kind == "Status" {
		out.Message = body.Message
		out.Code = body.Reason
		// Puzed Platform puts its own code first among the causes.
		if len(body.Details.Causes) > 0 && body.Details.Causes[0].Reason != "" {
			out.Code = body.Details.Causes[0].Reason
		}
		return out
	}
	out.Code = body.Code
	out.Message = body.Message
	if out.Message == "" {
		out.Message = body.Detail
	}
	if out.Message == "" {
		out.Message = body.Title
	}
	return out
}
