// Package api is the client for Deployer's API. The requests and shapes are generated from openapi/deployer.v1.yaml;
// this file adds the token, the version check and readable errors.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxResponse = 16 << 20

// Failure is an error the API answered with.
type Failure struct {
	Status    int
	Code      string
	Message   string
	RequestID string
}

func (f *Failure) Error() string {
	msg := f.Message
	if msg == "" {
		msg = fmt.Sprintf("The API answered %d %s.", f.Status, http.StatusText(f.Status))
	}
	if f.RequestID != "" && f.Status >= 500 {
		msg += " Request ID: " + f.RequestID
	}
	return msg
}

// Temporary reports whether the same request may work a little later.
func (f *Failure) Temporary() bool {
	return f.Status == http.StatusTooManyRequests || f.Status >= 500
}

// CheckURL accepts an https address, or plain http on this machine only, because every request carries a token.
func CheckURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%q is not an address such as https://deployer.example.com", raw)
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !IsLoopback(u.Hostname())) {
		return "", fmt.Errorf("%q must start with https://", raw)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// IsLoopback reports whether host is this machine.
func IsLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// SafeAddress reports whether an address that the API named may be opened: https, or plain http on this machine only.
func SafeAddress(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Host != "" && (u.Scheme == "https" || (u.Scheme == "http" && IsLoopback(u.Hostname())))
}

// HasCode reports whether err is the API's answer with this error code.
func HasCode(err error, code string) bool {
	var f *Failure
	return errors.As(err, &f) && f.Code == code
}

// WithoutAddress takes the address out of a failed request's error, for addresses that are themselves a secret.
func WithoutAddress(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// HTTPClient returns a client that never follows a redirect, so a token is sent only to the address it is for.
func HTTPClient() *http.Client {
	return &http.Client{
		Timeout:       60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// New returns a client for the API at baseURL. An empty token makes only the requests that need no sign-in.
func New(baseURL, token, version string, hc *http.Client) (*Client, error) {
	return NewClient(baseURL, WithHTTPClient(hc), WithRequestEditorFn(func(_ context.Context, r *http.Request) error {
		r.Header.Set("Accept", "application/json")
		r.Header.Set("User-Agent", "berth/"+version)
		r.Header.Set("X-CLI-Version", version)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		return nil
	}))
}

// Do reads a generated call's answer into T, or returns the API's error as a *Failure.
func Do[T any](resp *http.Response, err error) (T, error) {
	var out T
	body, err := read(resp, err)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return out, errors.New("the answer is not from a Deployer API; check the API address")
	}
	return out, nil
}

// Done is Do for calls that answer with nothing.
func Done(resp *http.Response, err error) error {
	_, err = read(resp, err)
	return err
}

func read(resp *http.Response, err error) ([]byte, error) {
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			return nil, fmt.Errorf("cannot reach the API: %w", ue.Err)
		}
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return nil, fmt.Errorf("read the API's answer: %w", err)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return body, nil
	}
	f := &Failure{Status: resp.StatusCode, RequestID: resp.Header.Get("X-Request-ID")}
	var e Error
	if json.Unmarshal(body, &e) == nil {
		f.Code, f.Message = e.Error.Code, e.Error.Message
	}
	return nil, f
}
