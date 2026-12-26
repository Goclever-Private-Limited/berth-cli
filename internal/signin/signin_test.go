package signin

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

func flow(t *testing.T, answers ...string) (Flow, *[]time.Duration) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		a := answers[0]
		if len(answers) > 1 {
			answers = answers[1:]
		}
		if a == `{"access_token":"ok"}` || a == `{}` {
			_, _ = io.WriteString(w, a)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":"`+a+`"}`)
	}))
	t.Cleanup(srv.Close)
	waits := &[]time.Duration{}
	return Flow{
		Settings: api.CliSignIn{ClientId: "c", DeviceAuthorizationUrl: srv.URL, TokenUrl: srv.URL}, HTTP: srv.Client(),
		Sleep: func(ctx context.Context, d time.Duration) error { *waits = append(*waits, d); return ctx.Err() },
	}, waits
}

func TestWait(t *testing.T) {
	code := Code{DeviceCode: "d", ExpiresIn: 600, Interval: 5}
	f, waits := flow(t, "authorization_pending", "slow_down", `{"access_token":"ok"}`)
	tok, err := f.Wait(context.Background(), code)
	if err != nil || tok.AccessToken != "ok" {
		t.Fatalf("%v %v", tok, err)
	}
	if w := *waits; len(w) != 3 || w[0] != 5*time.Second || w[2] != 10*time.Second {
		t.Fatalf("slow_down must add 5 seconds, waited %v", w)
	}
	for answer, want := range map[string]error{"access_denied": ErrDenied, "expired_token": ErrExpired, "invalid_grant": ErrExpired} {
		f, _ := flow(t, answer)
		if _, err := f.Wait(context.Background(), code); !errors.Is(err, want) {
			t.Errorf("%s: got %v", answer, err)
		}
	}
	f, _ = flow(t, "authorization_pending")
	f.Sleep = nil
	if _, err := f.Wait(context.Background(), Code{DeviceCode: "d", ExpiresIn: 1, Interval: 2}); !errors.Is(err, ErrExpired) {
		t.Fatalf("want the code to run out, got %v", err)
	}
	f, _ = flow(t, "invalid_client")
	if _, err := f.Wait(context.Background(), code); err == nil {
		t.Fatal("an unknown refusal must end the wait")
	}
}

func TestStartRefusesUnsafeAddresses(t *testing.T) {
	for _, bad := range []string{"http://example.com/device", "file:///etc/passwd", "javascript:alert(1)", ""} {
		f := Flow{Settings: api.CliSignIn{DeviceAuthorizationUrl: bad, TokenUrl: bad}, HTTP: http.DefaultClient}
		if _, err := f.Start(context.Background()); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
