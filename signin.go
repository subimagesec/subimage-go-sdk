package subimage

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// SignInError means that the client got no access token, so it never sent the request
// that needed one.
type SignInError struct {
	message    string
	temporary  bool
	retryAfter time.Duration
	cause      error
}

func (e *SignInError) Error() string { return "subimage: " + e.message }

// Unwrap returns the network error, if there was one.
func (e *SignInError) Unwrap() error { return e.cause }

// Temporary reports whether the same sign-in can succeed later.
func (e *SignInError) Temporary() bool { return e.temporary }

// A token that expires sooner than this isn't used, because it can expire on its way.
const tokenMargin = 10 * time.Second

// tokens gets one access token at a time and shares it between requests.
type tokens struct {
	http             *http.Client
	url              string
	clientID, secret string

	// turn holds one value while a request reads or replaces the token. It's a channel
	// so that a request that waits can stop when its context does.
	turn    chan struct{}
	token   string
	expires time.Time
}

func newTokens(httpClient *http.Client, url, clientID, secret string) *tokens {
	return &tokens{http: httpClient, url: url, clientID: clientID, secret: secret, turn: make(chan struct{}, 1)}
}

func (t *tokens) get(ctx context.Context) (string, error) {
	select {
	case t.turn <- struct{}{}:
		defer func() { <-t.turn }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if t.token != "" && time.Now().Before(t.expires) {
		return t.token, nil
	}
	// Round drops the monotonic clock, which stops while a computer sleeps.
	start := time.Now().Round(0)
	token, lifetime, err := t.request(ctx)
	if err != nil {
		return "", err
	}
	t.token, t.expires = token, start.Add(lifetime-tokenMargin)
	return token, nil
}

func (t *tokens) request(ctx context.Context) (string, time.Duration, error) {
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {t.clientID}, "client_secret": {t.secret}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, t.url, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")

	response, err := t.http.Do(request)
	if err != nil {
		return "", 0, &SignInError{message: fmt.Sprintf("can't get an access token: %s", err), temporary: isTemporary(err), cause: err}
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil && response.StatusCode == http.StatusOK {
		return "", 0, &SignInError{message: "the connection to the sign-in service was lost", temporary: true, cause: err}
	}
	var answer struct {
		AccessToken string  `json:"access_token"`
		ExpiresIn   float64 `json:"expires_in"`
		Error       string  `json:"error"`
	}
	// An answer in another form leaves the fields empty.
	_ = json.Unmarshal(body, &answer)
	if response.StatusCode != http.StatusOK || answer.AccessToken == "" {
		return "", 0, refusedSignIn(response, answer.Error)
	}
	return answer.AccessToken, time.Duration(answer.ExpiresIn * float64(time.Second)), nil
}

// oauthCodes are the errors that RFC 6749 defines for this request.
var oauthCodes = []string{"invalid_request", "invalid_client", "invalid_grant", "unauthorized_client", "unsupported_grant_type", "invalid_scope"}

// refusedSignIn never repeats anything else that the service says, because it can hold
// what was sent.
func refusedSignIn(response *http.Response, code string) error {
	status := response.StatusCode
	if isTemporaryStatus(status) {
		return &SignInError{
			message:    fmt.Sprintf("the sign-in service is unavailable (HTTP %d)", status),
			temporary:  true,
			retryAfter: parseRetryAfter(response.Header.Get("Retry-After")),
		}
	}
	reason := fmt.Sprintf("HTTP %d", status)
	if slices.Contains(oauthCodes, code) {
		reason += ", " + code
	}
	return &SignInError{message: fmt.Sprintf("can't sign in (%s). Check the client ID and the client secret, and that the API client still exists", reason)}
}
