// Package signin runs the OAuth device authorization grant (RFC 8628): it shows a code, the person approves it in a
// browser on any machine, and the API answers with the CLI's token.
package signin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

// Errors of a sign-in that did not finish.
var (
	ErrDenied  = errors.New("the sign-in was refused in the browser")
	ErrExpired = errors.New("the code expired before it was approved; run the command again")
)

// Code is a started sign-in.
type Code struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// Link is the address to open: with the code filled in when the service offers one.
func (c Code) Link() string {
	if c.VerificationURIComplete != "" {
		return c.VerificationURIComplete
	}
	return c.VerificationURI
}

// Flow is one sign-in against the service the API named.
type Flow struct {
	Settings api.CliSignIn
	HTTP     *http.Client
	// Device names this machine, so that the person who approves can recognise it.
	Device string
	// Client is berth and its version, as the list of terminals shows it.
	Client string
	// Sleep waits between polls; tests replace it.
	Sleep func(context.Context, time.Duration) error
}

// Start asks for a code.
func (f Flow) Start(ctx context.Context) (Code, error) {
	for _, u := range []string{f.Settings.DeviceAuthorizationUrl, f.Settings.TokenUrl} {
		if err := checkAddress(u); err != nil {
			return Code{}, err
		}
	}
	form := url.Values{"client_id": {f.Settings.ClientId}}
	if len(f.Settings.Scopes) > 0 {
		form.Set("scope", strings.Join(f.Settings.Scopes, " "))
	}
	if f.Device != "" {
		form.Set("device_name", f.Device)
	}
	var c Code
	status, _, err := f.post(ctx, f.Settings.DeviceAuthorizationUrl, form, &c)
	switch {
	case err != nil:
		return Code{}, err
	case status == http.StatusTooManyRequests:
		return Code{}, errors.New("too many sign-ins were started from this network; try again later")
	case status != http.StatusOK || c.DeviceCode == "" || c.UserCode == "":
		return Code{}, fmt.Errorf("the sign-in service answered %d; try again later", status)
	}
	// The link is opened in a browser, so it must be a web address on the sign-in service itself.
	if err := checkAddress(c.Link()); err != nil {
		return Code{}, err
	}
	if c.Interval < 1 {
		c.Interval = 5
	}
	return c, nil
}

// Token is what an approved sign-in gives.
type Token struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
}

// Wait polls until the person approves, and returns the token.
func (f Flow) Wait(ctx context.Context, c Code) (Token, error) {
	if c.ExpiresIn > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(ctx, time.Duration(c.ExpiresIn)*time.Second, ErrExpired)
		defer cancel()
	}
	interval := time.Duration(c.Interval) * time.Second
	for {
		if err := f.sleep(ctx, interval); err != nil {
			return Token{}, cause(ctx, err)
		}
		var tok Token
		status, code, err := f.post(ctx, f.Settings.TokenUrl, url.Values{
			"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
			"device_code": {c.DeviceCode}, "client_id": {f.Settings.ClientId},
		}, &tok)
		switch {
		case ctx.Err() != nil:
			return Token{}, cause(ctx, ctx.Err())
		case err != nil || status >= 500:
			continue // a dropped connection does not end the sign-in; the code's lifetime does
		case status == http.StatusOK && tok.AccessToken != "":
			return tok, nil
		case code == "authorization_pending":
		case code == "slow_down" || status == http.StatusTooManyRequests:
			interval += 5 * time.Second
		case code == "access_denied":
			return Token{}, ErrDenied
		case code == "expired_token" || code == "invalid_grant":
			return Token{}, ErrExpired
		default:
			return Token{}, fmt.Errorf("the sign-in service answered %d %s", status, code)
		}
	}
}

func cause(ctx context.Context, err error) error {
	if c := context.Cause(ctx); c != nil {
		return c
	}
	return err
}

func (f Flow) sleep(ctx context.Context, d time.Duration) error {
	if f.Sleep != nil {
		return f.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (f Flow) post(ctx context.Context, address string, form url.Values, out any) (status int, code string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if f.Client != "" {
		req.Header.Set("User-Agent", f.Client)
	}
	resp, err := f.HTTP.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("cannot reach the sign-in service: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, "", err
	}
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(body, out); err != nil {
			return 0, "", errors.New("the sign-in service's answer is not valid JSON")
		}
		return resp.StatusCode, "", nil
	}
	var e struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(body, &e)
	return resp.StatusCode, e.Error, nil
}

func checkAddress(raw string) error {
	if !api.SafeAddress(raw) {
		return fmt.Errorf("the API named an unsafe sign-in address, %q", raw)
	}
	return nil
}
