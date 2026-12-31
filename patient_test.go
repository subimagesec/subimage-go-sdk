package subimage_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/subimagesec/subimage-go-sdk"
)

// defaultClient has no WithHTTPClient, so it uses the HTTP client of the SDK.
func (s *tenant) defaultClient(t *testing.T) *subimage.Client {
	t.Helper()
	original := http.DefaultTransport
	http.DefaultTransport = s.transport
	t.Cleanup(func() { http.DefaultTransport = original })
	client, err := subimage.NewClient(
		subimage.WithEndpoint("http://localhost"),
		subimage.WithTokenURL("http://localhost/oauth2/token"),
		subimage.WithClientCredentials("client", testSecret),
	)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// inParts sends each part of a body after a wait.
func inParts(wait time.Duration, parts ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		for _, part := range parts {
			_ = http.NewResponseController(w).Flush()
			select {
			case <-time.After(wait):
			case <-r.Context().Done():
				return
			}
			_, _ = io.WriteString(w, part)
		}
	}
}

func TestSlowResponse(t *testing.T) {
	long := inParts(5*time.Minute, strings.Split(`{"rules":[]}`, "")...)
	silent := inParts(time.Hour, `{"rules":[]}`)
	ok := answer(200, `{"rules":[]}`)
	withKey := func(ctx context.Context, client *subimage.Client, _ ...subimage.RequestOption) error {
		return post(ctx, client, subimage.WithIdempotencyKey("a-key-for-one-item"))
	}
	impatient := func(s *tenant, t *testing.T) *subimage.Client {
		return s.client(t, subimage.WithHTTPClient(&http.Client{Transport: s.transport, Timeout: time.Minute}))
	}

	for name, test := range map[string]struct {
		client  func(*tenant, *testing.T) *subimage.Client
		do      operation
		answers []http.HandlerFunc
		calls   int
		fails   bool
	}{
		"read that keeps arriving for an hour":  {(*tenant).defaultClient, get, []http.HandlerFunc{long}, 1, false},
		"read that stops arriving":              {(*tenant).defaultClient, get, []http.HandlerFunc{silent, ok}, 1, true},
		"read that never begins":                {(*tenant).defaultClient, get, []http.HandlerFunc{stall, ok}, 2, false},
		"create with a key that stops arriving": {(*tenant).defaultClient, withKey, []http.HandlerFunc{silent, ok}, 2, false},
		"read over the caller's own limit":      {impatient, get, []http.HandlerFunc{long, ok}, 1, true},
		"create with a key over the own limit":  {impatient, withKey, []http.HandlerFunc{long, ok}, 2, false},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				tenant := newTenant(t, test.answers...)

				err := test.do(t.Context(), test.client(tenant, t))

				if (err != nil) != test.fails {
					t.Errorf("error = %v, want one: %t", err, test.fails)
				}
				if timeout, ok := errors.AsType[net.Error](err); err != nil && (!ok || !timeout.Timeout() || !errors.Is(err, context.DeadlineExceeded)) {
					t.Errorf("error = %v, want a timeout", err)
				}
				if got := len(tenant.received()); got != test.calls {
					t.Errorf("sent %d requests, want %d", got, test.calls)
				}
			})
		})
	}
}

func TestSilenceEndsARead(t *testing.T) {
	inTime(t, func(t *testing.T) {
		client := newTenant(t, stall, inParts(time.Hour, `{}`)).defaultClient(t)
		for _, want := range []string{"2m0s", "10m0s"} {
			limit, _ := time.ParseDuration(want)
			start := time.Now()

			err := get(t.Context(), client, subimage.WithMaxRetries(0))

			if waited := time.Since(start); err == nil || waited != limit || !strings.Contains(err.Error(), "nothing arrived for "+want) {
				t.Errorf("error = %v after %s, want one about the silence after %s", err, waited, limit)
			}
		}
	})
}

func TestSignInThatNeverAnswersIsTemporary(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t)
		tenant.signIn = stall

		err := get(t.Context(), tenant.defaultClient(t))

		if refusal, ok := errors.AsType[*subimage.SignInError](err); !ok || !refusal.Temporary() {
			t.Errorf("error = %v, want a temporary SignInError", err)
		}
	})
}

func TestCallerCanStopASlowResponse(t *testing.T) {
	inTime(t, func(t *testing.T) {
		client := newTenant(t, inParts(time.Minute, strings.Split(`{"rules":[]}`, "")...)).defaultClient(t)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
		defer cancel()
		start := time.Now()

		err := client.Do(ctx, "GET", "/api/things", nil, new(json.RawMessage))

		if waited := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || waited != 5*time.Minute {
			t.Errorf("error = %v after %s, want the caller's deadline", err, waited)
		}
	})
}
