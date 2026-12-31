package subimage_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/subimagesec/subimage-go-sdk"
)

type operation func(context.Context, *subimage.Client, ...subimage.RequestOption) error

func do(method string, options ...subimage.RequestOption) operation {
	return func(ctx context.Context, client *subimage.Client, more ...subimage.RequestOption) error {
		return client.Do(ctx, method, "/api/things/1", map[string]string{"name": "example"}, nil, append(options, more...)...)
	}
}

func TestRetries(t *testing.T) {
	ok := answer(200, `{}`)
	withKey := do("POST", subimage.WithIdempotencyKey("a-key-for-one-item"))

	for name, test := range map[string]struct {
		do      operation
		answers []http.HandlerFunc
		calls   int
		fails   bool
	}{
		"read after an outage":                  {get, []http.HandlerFunc{refuse(503, "error"), ok}, 2, false},
		"read after a lost connection":          {get, []http.HandlerFunc{disconnect, ok}, 2, false},
		"POST after a rate limit, cut off":      {post, []http.HandlerFunc{cutOff(429), ok}, 2, false},
		"read that keeps failing":               {get, []http.HandlerFunc{refuse(502, "error")}, 4, true},
		"read that the server broke on":         {get, []http.HandlerFunc{refuse(500, "internal_error")}, 1, true},
		"read of an endless answer":             {get, []http.HandlerFunc{endless}, 1, true},
		"replacement after an outage":           {do("PUT"), []http.HandlerFunc{refuse(503, "error"), ok}, 2, false},
		"delete after an outage":                {do("DELETE"), []http.HandlerFunc{refuse(504, "error"), ok}, 2, false},
		"POST with a key after an outage":       {withKey, []http.HandlerFunc{refuse(503, "error"), ok}, 2, false},
		"POST with a key, answer cut off":       {withKey, []http.HandlerFunc{cutOff(201), ok}, 2, false},
		"POST with a key that is in use":        {withKey, []http.HandlerFunc{refuse(409, "idempotency_key_in_use"), ok}, 2, false},
		"POST without a key, answer cut off":    {post, []http.HandlerFunc{cutOff(201)}, 1, true},
		"POST without a key after an outage":    {post, []http.HandlerFunc{refuse(503, "error")}, 1, true},
		"POST without a key, connection lost":   {post, []http.HandlerFunc{disconnect}, 1, true},
		"POST without a key after a rate limit": {post, []http.HandlerFunc{refuse(429, "rate_limited"), ok}, 2, false},
		"change after an outage":                {do("PATCH"), []http.HandlerFunc{refuse(503, "error")}, 1, true},
		"change while a secret is changing":     {do("PATCH"), []http.HandlerFunc{refuse(409, "credential_secret_changing"), ok}, 2, false},
		"change that conflicts":                 {do("PATCH"), []http.HandlerFunc{refuse(409, "configuration_changed")}, 1, true},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				tenant := newTenant(t, test.answers...)

				err := test.do(t.Context(), tenant.client(t))

				if (err != nil) != test.fails {
					t.Errorf("error = %v, want one: %t", err, test.fails)
				}
				if got := len(tenant.received()); got != test.calls {
					t.Errorf("sent %d requests, want %d", got, test.calls)
				}
			})
		})
	}
}

func TestMaxRetries(t *testing.T) {
	for name, test := range map[string]struct {
		client []subimage.ClientOption
		call   []subimage.RequestOption
		calls  int
	}{
		"client":           {[]subimage.ClientOption{subimage.WithMaxRetries(1)}, nil, 2},
		"client without":   {[]subimage.ClientOption{subimage.WithMaxRetries(0)}, nil, 1},
		"call over client": {[]subimage.ClientOption{subimage.WithMaxRetries(1)}, []subimage.RequestOption{subimage.WithMaxRetries(5)}, 6},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				tenant := newTenant(t, refuse(503, "error"))

				_ = get(t.Context(), tenant.client(t, test.client...), test.call...)

				if got := len(tenant.received()); got != test.calls {
					t.Errorf("sent %d requests, want %d", got, test.calls)
				}
			})
		})
	}
}

// A create that is repeated with another key or body would make a second item.
func TestARepeatedRequestIsTheSame(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, refuse(503, "error"), answer(201, `{}`))

		if err := post(t.Context(), tenant.client(t), subimage.WithIdempotencyKey("a-key-for-one-item")); err != nil {
			t.Fatal(err)
		}

		for _, call := range tenant.received() {
			if got := call.header.Get("Idempotency-Key"); got != "a-key-for-one-item" {
				t.Errorf("Idempotency-Key = %q, want the same key each time", got)
			}
			if call.body != `{"name":"example"}` {
				t.Errorf("body = %s, want the whole body each time", call.body)
			}
		}
	})
}

func TestWaitsGrowBetweenTries(t *testing.T) {
	inTime(t, func(t *testing.T) {
		var times []time.Time
		tenant := newTenant(t, func(w http.ResponseWriter, r *http.Request) {
			times = append(times, time.Now())
			refuse(503, "error")(w, r)
		})

		_ = get(t.Context(), tenant.client(t, subimage.WithMaxRetries(7)))

		for i, longest := range []time.Duration{1, 2, 4, 8, 16, 30, 30} {
			longest *= time.Second
			if wait := times[i+1].Sub(times[i]); wait < longest/2 || wait > longest {
				t.Errorf("wait %d = %s, want %s to %s", i+1, wait, longest/2, longest)
			}
		}
	})
}

func TestRetryWaitsAsLongAsTheServerAsks(t *testing.T) {
	for name, retryAfter := range map[string]func() string{
		"in seconds": func() string { return "90" },
		"as a date":  func() string { return time.Now().Add(90 * time.Second).UTC().Format(http.TimeFormat) },
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				tenant := newTenant(t, refuse(429, "rate_limited", "Retry-After", retryAfter()), answer(200, `{}`))
				start := time.Now()

				err := get(t.Context(), tenant.client(t))

				if waited := time.Since(start); err != nil || waited != 90*time.Second {
					t.Errorf("error = %v after %s, want a success after 90 seconds", err, waited)
				}
			})
		})
	}
}

func TestRetryDoesNotWaitForAnHour(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(429, `{"success":false,"error":"rate_limited"}`, "Retry-After", "3600"))
		start := time.Now()

		err := get(t.Context(), tenant.client(t))

		if waited := time.Since(start); waited != 0 || code(err) != "rate_limited" {
			t.Errorf("error = %v after %s, want rate_limited at once", err, waited)
		}
	})
}

func TestEachTryHasATimeLimit(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, stall, answer(200, `{}`))
		impatient := &http.Client{Transport: tenant.transport, Timeout: time.Minute}

		if err := get(t.Context(), tenant.client(t, subimage.WithHTTPClient(impatient))); err != nil {
			t.Errorf("error = %v, want a success on the second try", err)
		}
	})
}

func TestCanceledContextEndsACall(t *testing.T) {
	for name, prepare := range map[string]func(*tenant){
		"while it waits for the answer":  func(s *tenant) { s.answers = []http.HandlerFunc{stall} },
		"while it waits to try again":    func(s *tenant) { s.answers = []http.HandlerFunc{refuse(503, "error", "Retry-After", "60")} },
		"while it signs in":              func(s *tenant) { s.signIn = stall },
		"while another call is slow too": func(s *tenant) { s.signIn = stall },
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				tenant := newTenant(t)
				prepare(tenant)
				client := tenant.client(t)
				if name == "while another call is slow too" {
					other, stop := context.WithCancel(t.Context())
					defer stop()
					go func() { _ = get(other, client) }()
					synctest.Wait()
					defer func() {
						if signIns := len(tenant.receivedSignIns()); signIns != 1 {
							t.Errorf("signed in %d times, want once for both calls", signIns)
						}
					}()
				}
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				start := time.Now()

				err := get(ctx, client)

				if waited := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || waited != time.Second {
					t.Errorf("error = %v after %s, want the deadline after a second", err, waited)
				}
			})
		})
	}
}

// failingDial is a network where nothing listens at the address, or where there is no such
// address.
func failingDial(cause error, dials *int) *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		*dials++
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: cause}
	}}}
}

func TestNetworkThatCannotConnect(t *testing.T) {
	for name, test := range map[string]struct {
		cause error
		dials int
	}{
		"refused connection": {errors.New("connection refused"), 4},
		"unknown host":       {&net.DNSError{Err: "no such host", Name: "typo", IsNotFound: true}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				dials := 0

				err := post(t.Context(), newTenant(t).client(t, subimage.WithHTTPClient(failingDial(test.cause, &dials))))

				if dials != test.dials {
					t.Errorf("tried to connect %d times, want %d", dials, test.dials)
				}
				if err == nil || subimage.MayHaveApplied(err) {
					t.Errorf("error = %v, want one where MayHaveApplied is false", err)
				}
			})
		})
	}
}

func TestRequestThatWasNeverSent(t *testing.T) {
	for name, test := range map[string]struct {
		cause error
		dials int
	}{
		"is repeated":                       {errors.New("connection refused"), 4},
		"isn't repeated to an unknown host": {&net.DNSError{Err: "no such host", Name: "typo", IsNotFound: true}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				tenant := newTenant(t)
				connect, dials := tenant.transport.DialContext, 0
				// The sign-in service answers, and then nothing listens at the endpoint.
				signInOnly := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
					if len(tenant.receivedSignIns()) > 0 {
						dials++
						return nil, &net.OpError{Op: "dial", Net: network, Err: test.cause}
					}
					return connect(ctx, network, address)
				}}

				err := post(t.Context(), tenant.client(t, subimage.WithHTTPClient(&http.Client{Transport: signInOnly})))

				if err == nil || subimage.MayHaveApplied(err) || dials != test.dials {
					t.Errorf("error = %v after %d connections, want one where MayHaveApplied is false after %d", err, dials, test.dials)
				}
			})
		})
	}
}

func TestMayHaveApplied(t *testing.T) {
	withKey := do("POST", subimage.WithIdempotencyKey("a-key-for-one-item"))
	for name, test := range map[string]struct {
		do      operation
		answers []http.HandlerFunc
		want    bool
	}{
		"refused":                        {post, []http.HandlerFunc{refuse(422, "validation_error")}, false},
		"failed on the server":           {post, []http.HandlerFunc{refuse(500, "internal_error")}, true},
		"no answer":                      {post, []http.HandlerFunc{disconnect}, true},
		"answer cut off":                 {post, []http.HandlerFunc{cutOff(201)}, true},
		"redirect to what it made":       {post, []http.HandlerFunc{answer(303, `{}`, "Location", "/api/things/1")}, true},
		"answer that isn't JSON":         {post, []http.HandlerFunc{webPage(200)}, true},
		"answer that never ends":         {post, []http.HandlerFunc{endless}, true},
		"an earlier try still runs":      {withKey, []http.HandlerFunc{refuse(409, "idempotency_key_in_use")}, true},
		"an earlier try left nothing":    {withKey, []http.HandlerFunc{refuse(409, "idempotency_item_missing")}, true},
		"refused after a lost answer":    {withKey, []http.HandlerFunc{disconnect, refuse(422, "validation_error")}, true},
		"read that failed on the server": {get, []http.HandlerFunc{refuse(500, "internal_error")}, false},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				err := test.do(t.Context(), newTenant(t, test.answers...).client(t))

				if err == nil || subimage.MayHaveApplied(err) != test.want {
					t.Errorf("error = %v, want one where MayHaveApplied is %t", err, test.want)
				}
			})
		})
	}
}

// Without this, the case "refused after a lost answer" could pass after one request.
func TestRefusalAfterALostAnswerIsReported(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, disconnect, refuse(422, "validation_error"))

		err := post(t.Context(), tenant.client(t), subimage.WithIdempotencyKey("a-key-for-one-item"))

		if len(tenant.received()) != 2 || code(err) != "validation_error" {
			t.Errorf("error = %v after %d requests, want validation_error after 2", err, len(tenant.received()))
		}
	})
}

func TestMayHaveAppliedIfTheContextEndsForAnyReason(t *testing.T) {
	inTime(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		tenant := newTenant(t, func(w http.ResponseWriter, r *http.Request) {
			cancel(&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("another connection was refused")})
			stall(w, r)
		})

		if err := post(ctx, tenant.client(t)); !subimage.MayHaveApplied(err) {
			t.Errorf("error = %v, want one where MayHaveApplied is true", err)
		}
	})
}

func TestMayHaveAppliedIfTheCallerStopsWaiting(t *testing.T) {
	inTime(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()

		err := post(ctx, newTenant(t, stall).client(t))

		if !subimage.MayHaveApplied(err) {
			t.Errorf("error = %v, want one where MayHaveApplied is true", err)
		}
	})
}

func TestUnreadableResultMayHaveApplied(t *testing.T) {
	inTime(t, func(t *testing.T) {
		var number int

		err := newTenant(t, answer(200, `{}`)).client(t).Do(t.Context(), "POST", "/api/things", nil, &number)

		if err == nil || !subimage.MayHaveApplied(err) {
			t.Errorf("error = %v, want one where MayHaveApplied is true", err)
		}
	})
}

func TestNoErrorIsNotUncertain(t *testing.T) {
	if subimage.MayHaveApplied(nil) {
		t.Error("MayHaveApplied(nil) = true, want false")
	}
}
