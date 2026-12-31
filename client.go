package subimage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime/debug"
	"strings"
	"time"
)

const (
	defaultTokenURL   = "https://auth.subimage.io/oauth2/token"
	defaultMaxRetries = 3
	// Verifying a credential calls its provider while the request waits.
	longestSilence = 2 * time.Minute
	// Subimage compresses a response while it makes it, so a slow export can pause for
	// longer than it takes to make its next part.
	longestPause = 10 * time.Minute
)

// NewClient returns a client. It needs [WithEndpoint] and [WithClientCredentials], and
// reads no environment variables. It sends nothing: the first call signs in.
func NewClient(options ...ClientOption) (*Client, error) {
	settings := clientSettings{
		tokenURL:    defaultTokenURL,
		maxRetries:  defaultMaxRetries,
		http:        &http.Client{Transport: patient{}},
		deprecation: logDeprecations(),
	}
	for _, option := range options {
		option.applyToClient(&settings)
	}

	if settings.endpoint == "" {
		return nil, errors.New("subimage: the endpoint is missing. Set WithEndpoint, or SUBIMAGE_ENDPOINT for NewClientFromEnv")
	}
	endpoint, err := parseAddress(strings.TrimRight(settings.endpoint, "/"))
	if err != nil {
		return nil, fmt.Errorf("subimage: the endpoint %w", err)
	}
	if endpoint.Path != "" {
		return nil, errors.New("subimage: the endpoint can't have a path. Use the address of your tenant, such as https://example.subimage.io")
	}
	tokenURL, err := parseAddress(settings.tokenURL)
	if err != nil {
		return nil, fmt.Errorf("subimage: the token URL %w", err)
	}
	if settings.clientID == "" || settings.clientSecret == "" {
		return nil, errors.New("subimage: the client ID or the client secret is missing. Set WithClientCredentials, or SUBIMAGE_CLIENT_ID and SUBIMAGE_CLIENT_SECRET for NewClientFromEnv")
	}
	if err := checkMaxRetries(settings.maxRetries); err != nil {
		return nil, err
	}

	httpClient := *cmp.Or(settings.http, http.DefaultClient)
	// A redirect would send the access token to an address that nobody configured.
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return clientOf(&sender{
		endpoint:    endpoint.String(),
		http:        &httpClient,
		tokens:      newTokens(&httpClient, tokenURL.String(), settings.clientID, settings.clientSecret),
		userAgent:   strings.TrimSpace(settings.userAgent + " subimage-go/" + version()),
		maxRetries:  settings.maxRetries,
		deprecation: settings.deprecation,
	}), nil
}

// NewClientFromEnv is [NewClient] with the settings from the following environment
// variables. An option wins over a variable.
//
//   - SUBIMAGE_ENDPOINT
//   - SUBIMAGE_CLIENT_ID
//   - SUBIMAGE_CLIENT_SECRET
//   - SUBIMAGE_TOKEN_URL, which is optional
func NewClientFromEnv(options ...ClientOption) (*Client, error) {
	environment := []ClientOption{
		WithEndpoint(os.Getenv("SUBIMAGE_ENDPOINT")),
		WithClientCredentials(os.Getenv("SUBIMAGE_CLIENT_ID"), os.Getenv("SUBIMAGE_CLIENT_SECRET")),
	}
	if tokenURL := os.Getenv("SUBIMAGE_TOKEN_URL"); tokenURL != "" {
		environment = append(environment, WithTokenURL(tokenURL))
	}
	return NewClient(append(environment, options...)...)
}

// Endpoint returns the tenant's address in one spelling, so that you can compare two
// of them.
func (c *Client) Endpoint() string { return c.sender.endpoint }

// Do calls an operation that this version of the SDK has no method for. The path starts
// with a slash, and can have a query string. Do sends body as JSON unless it's nil, and
// decodes the response into result unless that's nil. A result of type
// *[encoding/json.RawMessage] or *string receives the response as it is. The body can hold
// a [Secret] in a map or in a type of this package, but not in a struct of your own.
//
// Do repeats a POST or a PATCH after a lost connection only if you set
// [WithIdempotencyKey]. Set it only if the operation supports it.
func (c *Client) Do(ctx context.Context, method, path string, body, result any, options ...RequestOption) error {
	if !strings.HasPrefix(path, "/") {
		return errors.New("subimage: the path must start with a slash")
	}
	template, _, _ := strings.Cut(path, "?")
	return c.sender.do(ctx, operation{
		method:         strings.ToUpper(method),
		template:       template,
		path:           path,
		accept:         "*/*",
		takesScope:     true,
		takesKey:       true,
		leavesKeyUnset: true,
	}, body, result, options)
}

func parseAddress(raw string) (*url.URL, error) {
	address, err := url.Parse(raw)
	// The value itself stays out of the message, because it can hold a password.
	if err != nil || address.Host == "" || address.User != nil || strings.ContainsAny(raw, "?#") {
		return nil, errors.New("isn't a valid address. Use a form such as https://example.subimage.io")
	}
	address.Scheme, address.Host = strings.ToLower(address.Scheme), strings.ToLower(address.Host)
	if address.Scheme != "https" && (address.Scheme != "http" || !isLoopback(address.Hostname())) {
		return nil, errors.New("must start with https://")
	}
	defaultPort := map[string]string{"https": ":443", "http": ":80"}[address.Scheme]
	address.Host = strings.TrimSuffix(address.Host, defaultPort)
	return address, nil
}

func isLoopback(host string) bool {
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}

// version is the release of this module that the program was built with.
func version() string {
	const module = "github.com/subimagesec/subimage-go-sdk"
	build, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	for _, dependency := range build.Deps {
		if dependency.Path == module && strings.HasPrefix(dependency.Version, "v") {
			return strings.TrimPrefix(dependency.Version, "v")
		}
	}
	return "unknown"
}
