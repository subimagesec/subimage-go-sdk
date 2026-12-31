package subimage_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/subimagesec/subimage-go-sdk"
)

const testSecret = "a-secret-that-nothing-may-print"

// tenant is a Subimage tenant and its sign-in service. Each call to the API takes the next
// answer, and the last one repeats.
type tenant struct {
	answers   []http.HandlerFunc
	signIn    http.HandlerFunc
	transport *http.Transport

	mu      sync.Mutex
	calls   []call
	signIns []call
}

type call struct {
	method, path, query, body string
	header                    http.Header
}

// inTime runs a test with a clock that jumps ahead while everything waits, so a test of a
// long wait takes no time. The network is in memory, because the clock can't jump during a
// real one.
func inTime(t *testing.T, test func(t *testing.T)) {
	t.Helper()
	synctest.Test(t, test)
}

// newTenant works only inside inTime.
func newTenant(t *testing.T, answers ...http.HandlerFunc) *tenant {
	t.Helper()
	tenant := &tenant{answers: answers, signIn: answer(200, `{"access_token":"token-1","token_type":"bearer","expires_in":3600}`)}
	connections := memoryListener{make(chan net.Conn), make(chan struct{})}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenant.record(r)(w, r)
	})}
	go func() { _ = server.Serve(connections) }()
	tenant.transport = &http.Transport{DialContext: connections.dial}
	t.Cleanup(func() {
		tenant.transport.CloseIdleConnections()
		_ = server.Close()
	})
	return tenant
}

func (s *tenant) record(r *http.Request) http.HandlerFunc {
	body, _ := io.ReadAll(r.Body)
	received := call{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, string(body), r.Header.Clone()}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.URL.Path == "/oauth2/token" {
		s.signIns = append(s.signIns, received)
		return s.signIn
	}
	s.calls = append(s.calls, received)
	return s.answers[min(len(s.calls), len(s.answers))-1]
}

// received returns the calls to the API so far, without the sign-ins.
func (s *tenant) received() []call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

func (s *tenant) receivedSignIns() []call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.signIns)
}

func (s *tenant) client(t *testing.T, options ...subimage.ClientOption) *subimage.Client {
	t.Helper()
	client, err := subimage.NewClient(append([]subimage.ClientOption{
		subimage.WithEndpoint("http://localhost"),
		subimage.WithTokenURL("http://localhost/oauth2/token"),
		subimage.WithClientCredentials("client", testSecret),
		subimage.WithHTTPClient(&http.Client{Transport: s.transport}),
	}, options...)...)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

type memoryListener struct {
	accepted chan net.Conn
	closed   chan struct{}
}

func (l memoryListener) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.accepted <- server:
		return client, nil
	case <-l.closed:
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (l memoryListener) Accept() (net.Conn, error) {
	select {
	case connection := <-l.accepted:
		return connection, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l memoryListener) Close() error   { close(l.closed); return nil }
func (l memoryListener) Addr() net.Addr { return &net.UnixAddr{Name: "memory"} }

func answer(status int, body string, header ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		for i := 0; i < len(header); i += 2 {
			w.Header().Set(header[i], header[i+1])
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func refuse(status int, code string, header ...string) http.HandlerFunc {
	return answer(status, fmt.Sprintf(`{"success":false,"error":%q,"message":"No.","details":null}`, code), header...)
}

// webPage answers as a proxy or a wrong address does.
func webPage(status int) http.HandlerFunc {
	return answer(status, "<html></html>", "Content-Type", "text/html")
}

// cutOff sends the status and half of the body.
func cutOff(status int) http.HandlerFunc {
	return answer(status, `{"id":`, "Content-Length", strconv.Itoa(100))
}

// endless answers with a body that never stops.
func endless(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	for chunk := make([]byte, 1<<20); ; {
		if _, err := w.Write(chunk); err != nil {
			return
		}
	}
}

func disconnect(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }

// stall never answers.
func stall(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }

func get(ctx context.Context, client *subimage.Client, options ...subimage.RequestOption) error {
	return client.Do(ctx, "GET", "/api/things/1", nil, new(json.RawMessage), options...)
}

func post(ctx context.Context, client *subimage.Client, options ...subimage.RequestOption) error {
	return client.Do(ctx, "POST", "/api/things", map[string]string{"name": "example"}, new(json.RawMessage), options...)
}
