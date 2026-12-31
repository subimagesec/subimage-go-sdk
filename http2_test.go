package subimage_test

import (
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/subimagesec/subimage-go-sdk"
)

// resettingServer speaks just enough HTTP/2 to take each request and then reset it, which
// makes Go's own client send some requests again. It returns its address and how many
// requests it took.
func resettingServer(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	requests := new(atomic.Int32)
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go reset(connection, requests)
		}
	}()
	return "http://" + listener.Addr().String(), requests
}

func reset(connection net.Conn, requests *atomic.Int32) {
	defer connection.Close()
	const headers, resetStream, settings, protocolError = 1, 3, 4, 1
	frame := func(kind byte, stream uint32, payload []byte) {
		head := binary.BigEndian.AppendUint32(nil, uint32(len(payload))<<8|uint32(kind))
		head = binary.BigEndian.AppendUint32(append(head, 0), stream)
		_, _ = connection.Write(append(head, payload...))
	}
	if _, err := io.CopyN(io.Discard, connection, int64(len("PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"))); err != nil {
		return
	}
	frame(settings, 0, nil)
	for head := make([]byte, 9); ; {
		if _, err := io.ReadFull(connection, head); err != nil {
			return
		}
		length := int64(binary.BigEndian.Uint32(head) >> 8)
		if _, err := io.CopyN(io.Discard, connection, length); err != nil {
			return
		}
		if head[3] == headers {
			requests.Add(1)
			frame(resetStream, binary.BigEndian.Uint32(head[5:]), binary.BigEndian.AppendUint32(nil, protocolError))
		}
	}
}

// signedIn answers the sign-in, and sends everything else on.
type signedIn struct{ next http.RoundTripper }

func (s signedIn) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.Path != "/oauth2/token" {
		return s.next.RoundTrip(request)
	}
	return &http.Response{StatusCode: 200, Request: request, Body: io.NopCloser(
		strings.NewReader(`{"access_token":"token-1","expires_in":3600}`))}, nil
}

func TestHTTP2DoesNotRepeatAChangeByItself(t *testing.T) {
	for name, body := range map[string]any{"without a body": nil, "with a body": map[string]string{"name": "example"}} {
		t.Run(name, func(t *testing.T) {
			address, requests := resettingServer(t)
			protocols := new(http.Protocols)
			protocols.SetUnencryptedHTTP2(true)
			transport := &http.Transport{Protocols: protocols}
			t.Cleanup(transport.CloseIdleConnections)
			client, err := subimage.NewClient(
				subimage.WithEndpoint(address),
				subimage.WithClientCredentials("client", testSecret),
				subimage.WithHTTPClient(&http.Client{Transport: signedIn{transport}}))
			if err != nil {
				t.Fatal(err)
			}

			err = client.Do(t.Context(), "POST", "/api/things", body, nil)

			if !subimage.MayHaveApplied(err) || requests.Load() != 1 {
				t.Errorf("error = %v after %d requests, want one where MayHaveApplied is true after 1", err, requests.Load())
			}
		})
	}
}
