package subimage

import (
	"context"
	"errors"
	"net/http"
)

// ClientOption is a setting for [NewClient].
type ClientOption interface{ applyToClient(*clientSettings) }

// RequestOption is a setting for one call.
type RequestOption interface{ applyToRequest(*requestSettings) }

// Option is a setting for a client or for one call. The one for a call wins.
type Option interface {
	ClientOption
	RequestOption
}

type clientSettings struct {
	endpoint, tokenURL     string
	clientID, clientSecret string
	userAgent              string
	http                   *http.Client
	maxRetries             int
	deprecation            func(context.Context, Deprecation)
}

type requestSettings struct {
	maxRetries     int
	idempotencyKey *string
	scope          *string
}

type clientOption func(*clientSettings)

func (o clientOption) applyToClient(settings *clientSettings) { o(settings) }

type requestOption func(*requestSettings)

func (o requestOption) applyToRequest(settings *requestSettings) { o(settings) }

// WithEndpoint sets the address of your tenant, such as https://example.subimage.io.
func WithEndpoint(address string) ClientOption {
	return clientOption(func(s *clientSettings) { s.endpoint = address })
}

// WithClientCredentials sets the ID and the secret of an API client.
func WithClientCredentials(id, secret string) ClientOption {
	return clientOption(func(s *clientSettings) { s.clientID, s.clientSecret = id, secret })
}

// WithTokenURL sets where the client exchanges its credentials for an access token. You
// need it only if Subimage gave you another address than the usual one.
func WithTokenURL(address string) ClientOption {
	return clientOption(func(s *clientSettings) { s.tokenURL = address })
}

// WithHTTPClient sets the HTTP client, for example to use a proxy or another timeout.
// Without this option, a try fails when no response begins for 2 minutes, or when one
// pauses for 10 minutes. A response that keeps arriving can take as long as it needs. The
// Timeout of your own client is for each whole try, so [FindingsService.Export] can need a
// long one. The SDK never follows a redirect, whatever the client's CheckRedirect says.
func WithHTTPClient(client *http.Client) ClientOption {
	return clientOption(func(s *clientSettings) { s.http = client })
}

// WithUserAgent puts the name of your program, such as example-tool/1.2, before the
// SDK's own name in the User-Agent header.
func WithUserAgent(name string) ClientOption {
	return clientOption(func(s *clientSettings) { s.userAgent = name })
}

// WithDeprecationHandler replaces what happens when Subimage answers that an operation
// is deprecated. The default logs one warning for each operation with [log/slog]. The
// handler gets the context of the call, and runs for every response, also at the same
// time for calls that run at the same time. A nil handler ignores deprecations.
func WithDeprecationHandler(handler func(context.Context, Deprecation)) ClientOption {
	if handler == nil {
		handler = func(context.Context, Deprecation) {}
	}
	return clientOption(func(s *clientSettings) { s.deprecation = handler })
}

type maxRetries int

func (n maxRetries) applyToClient(settings *clientSettings)   { settings.maxRetries = int(n) }
func (n maxRetries) applyToRequest(settings *requestSettings) { settings.maxRetries = int(n) }

// WithMaxRetries sets how many times the SDK repeats a request that failed for a reason
// that can pass. The default is 3, and 0 turns retries off.
func WithMaxRetries(n int) Option { return maxRetries(n) }

func checkMaxRetries(n int) error {
	if n < 0 {
		return errors.New("subimage: the number of retries can't be negative")
	}
	return nil
}

// WithIdempotencyKey sets the key that tells Subimage that two creates are the same one.
// It has 16 to 255 characters, and Subimage remembers it for 24 hours.
//
// Without this option, the SDK makes a key for each create, so its own retries never make
// a second item. Set one if your program can stop and start the same create again.
func WithIdempotencyKey(key string) RequestOption {
	return requestOption(func(s *requestSettings) { s.idempotencyKey = &key })
}

// WithScope reads as somebody who sees only the scope with this ID.
func WithScope(id string) RequestOption {
	return requestOption(func(s *requestSettings) { s.scope = &id })
}
