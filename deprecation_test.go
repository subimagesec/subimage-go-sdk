package subimage_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/subimagesec/subimage-go-sdk"
)

func deprecated(answer func(int, string, ...string) http.HandlerFunc, status int, body string) http.HandlerFunc {
	return answer(status, body,
		"Deprecation", "@1798761600",
		"Sunset", "Wed, 30 Jun 2027 23:59:59 GMT",
		"Link", `</api/new/1?name=private>; rel="successor-version"`)
}

var notice = subimage.Deprecation{
	Operation:   "GET /api/things/1",
	Sunset:      time.Date(2027, 6, 30, 23, 59, 59, 0, time.UTC),
	Replacement: "/api/new/1",
}

// notices calls the tenant twice, and returns what the handler received.
func notices(t *testing.T, answer http.HandlerFunc) []subimage.Deprecation {
	t.Helper()
	var received []subimage.Deprecation
	client := newTenant(t, answer).client(t, subimage.WithDeprecationHandler(func(_ context.Context, d subimage.Deprecation) {
		received = append(received, d)
	}))
	for range 2 {
		_ = get(t.Context(), client)
	}
	return received
}

func TestDeprecationHandlerCanMakeACall(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, deprecated(answer, 200, `{}`), answer(200, `{}`))
		tenant.transport.MaxConnsPerHost = 1
		ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
		defer cancel()
		var client *subimage.Client
		var err error
		client = tenant.client(t, subimage.WithDeprecationHandler(func(ctx context.Context, _ subimage.Deprecation) {
			err = get(ctx, client)
		}))

		if outer := get(ctx, client); outer != nil || err != nil {
			t.Errorf("errors = %v and %v, want none", outer, err)
		}
	})
}

func TestDeprecationHandler(t *testing.T) {
	for name, test := range map[string]struct {
		answer http.HandlerFunc
		want   []subimage.Deprecation
	}{
		"current operation": {answer(200, `{}`), nil},
		"every success":     {deprecated(answer, 200, `{}`), []subimage.Deprecation{notice, notice}},
		"every refusal":     {deprecated(refuse, 404, "not_found"), []subimage.Deprecation{notice, notice}},
		"replacement with a host": {
			answer(200, `{}`, "Deprecation", "@1798761600", "Link", `<https://example.subimage.io/api/new/1?name=private>; rel="successor-version"`),
			slices.Repeat([]subimage.Deprecation{{Operation: "GET /api/things/1", Replacement: "/api/new/1"}}, 2),
		},
		"notice without a date": {
			answer(200, `{}`, "Deprecation", "@1798761600"),
			[]subimage.Deprecation{{Operation: "GET /api/things/1"}, {Operation: "GET /api/things/1"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				if got := notices(t, test.answer); !slices.Equal(got, test.want) {
					t.Errorf("notices = %v, want %v", got, test.want)
				}
			})
		})
	}
}

func TestDeprecationHandlerGetsTheContextOfTheCall(t *testing.T) {
	inTime(t, func(t *testing.T) {
		type key struct{}
		var got any
		client := newTenant(t, deprecated(answer, 200, `{}`)).client(t, subimage.WithDeprecationHandler(func(ctx context.Context, _ subimage.Deprecation) {
			got = ctx.Value(key{})
		}))

		_ = get(context.WithValue(t.Context(), key{}, "mine"), client)

		if got != "mine" {
			t.Errorf("value = %v, want the caller's", got)
		}
	})
}

// captureLog returns what the default logger writes during a test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var log bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	return &log
}

func TestDeprecationIsLoggedOnceByDefault(t *testing.T) {
	log := captureLog(t)
	inTime(t, func(t *testing.T) {
		client := newTenant(t, deprecated(answer, 200, `{}`)).client(t)

		for range 2 {
			_ = get(t.Context(), client)
		}
	})

	want := "GET /api/things/1 is deprecated and stops working after 2027-06-30. Its replacement is /api/new/1. Upgrade the Subimage SDK to a version that uses the replacement."
	if got := strings.Count(log.String(), want); got != 1 {
		t.Errorf("logged it %d times, want once:\n%s", got, log)
	}
	if !strings.Contains(log.String(), "level=WARN") {
		t.Errorf("log = %s, want a warning", log)
	}
}

func TestNilHandlerIgnoresDeprecations(t *testing.T) {
	log := captureLog(t)
	inTime(t, func(t *testing.T) {
		client := newTenant(t, deprecated(answer, 200, `{}`)).client(t, subimage.WithDeprecationHandler(nil))

		if err := get(t.Context(), client); err != nil {
			t.Error(err)
		}
	})

	if log.Len() != 0 {
		t.Errorf("log = %s, want nothing", log)
	}
}
