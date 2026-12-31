package subimage

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	randv2 "math/rand/v2"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	firstWait   = time.Second
	longestWait = 30 * time.Second
	// A longer Retry-After ends the call, because sending the request sooner than the
	// server asked can't work.
	longestRetryAfter = 2 * time.Minute
	// Far more than a page of the largest items takes.
	longestBody = 64 << 20
)

// operation is one operation of the API, with the path of one call to it.
type operation struct {
	method string
	// template is the path before the IDs are filled in. Deprecations name it.
	template string
	path     string
	// accept is the media type of the answer, if it isn't JSON.
	accept string
	// onlyReads marks a POST that changes nothing, so it's safe to repeat.
	onlyReads bool
	// takesScope and takesKey say which headers the operation supports.
	takesScope, takesKey bool
	// leavesKeyUnset stops the SDK from making a key when the caller gives none.
	leavesKeyUnset bool
}

func (o operation) reads() bool {
	return o.method == http.MethodGet || o.method == http.MethodHead || o.onlyReads
}

// sender signs each request, repeats the ones that are safe to repeat, and turns every
// refusal into an error.
type sender struct {
	endpoint    string
	http        *http.Client
	tokens      *tokens
	userAgent   string
	maxRetries  int
	deprecation func(context.Context, Deprecation)
}

func (s *sender) do(ctx context.Context, op operation, body, result any, options []RequestOption) error {
	header, retries, err := s.settings(op, options)
	if err != nil {
		return err
	}
	var content []byte
	if body != nil {
		if content, err = encode(body); err != nil {
			return fmt.Errorf("subimage: can't write the request as JSON: %w", err)
		}
		header.Set("Content-Type", "application/json")
	}
	answer, err := s.repeat(ctx, op, header, content, retries)
	if err != nil {
		return err
	}
	if err := decode(answer, result); err != nil {
		return op.failedAfterSending(fmt.Errorf("subimage: can't read the response of %s %s: %w", op.method, op.template, err))
	}
	return nil
}

func (s *sender) settings(op operation, options []RequestOption) (http.Header, int, error) {
	settings := requestSettings{maxRetries: s.maxRetries}
	for _, option := range options {
		option.applyToRequest(&settings)
	}
	if err := checkMaxRetries(settings.maxRetries); err != nil {
		return nil, 0, err
	}
	header := http.Header{}
	header.Set("User-Agent", s.userAgent)
	header.Set("Accept", op.accept)
	if op.accept == "" {
		header.Set("Accept", "application/json")
	}
	if key := settings.idempotencyKey; key != nil {
		if !op.takesKey {
			return nil, 0, fmt.Errorf("subimage: %s %s doesn't support WithIdempotencyKey", op.method, op.template)
		}
		if len(*key) < 16 || len(*key) > 255 {
			return nil, 0, errors.New("subimage: an idempotency key has 16 to 255 characters")
		}
		header.Set("Idempotency-Key", *key)
	} else if op.takesKey && !op.leavesKeyUnset {
		header.Set("Idempotency-Key", rand.Text())
	}
	if scope := settings.scope; scope != nil {
		if !op.takesScope {
			return nil, 0, fmt.Errorf("subimage: %s %s doesn't support WithScope", op.method, op.template)
		}
		if *scope == "" {
			return nil, 0, errors.New("subimage: the ID of the scope is empty")
		}
		header.Set("X-Scope-Id", *scope)
	}
	return header, settings.maxRetries, nil
}

// answer is a response that the API accepted, with its whole body.
type answer struct {
	mediaType string
	body      []byte
}

func (s *sender) repeat(ctx context.Context, op operation, header http.Header, body []byte, retries int) (answer, error) {
	repeatable := op.reads() || op.method == http.MethodPut || op.method == http.MethodDelete || header.Get("Idempotency-Key") != ""
	mayHaveApplied := false
	for try := 0; ; try++ {
		result, err := s.send(ctx, op, header, body)
		if err == nil {
			return result, nil
		}
		wait, retry := nextTry(err, repeatable, try)
		if mayHaveApplied = mayHaveApplied || MayHaveApplied(err); mayHaveApplied {
			err = uncertain{err}
		}
		if !retry || try >= retries || ctx.Err() != nil {
			return answer{}, err
		}
		select {
		case <-ctx.Done():
			return answer{}, fmt.Errorf("%w while waiting to try again after: %w", ctx.Err(), err)
		case <-time.After(wait):
		}
	}
}

func (s *sender) send(ctx context.Context, op operation, header http.Header, body []byte) (answer, error) {
	token, err := s.tokens.get(ctx)
	if err != nil {
		return answer{}, err
	}
	request, err := http.NewRequestWithContext(ctx, op.method, s.endpoint+op.path, bytes.NewReader(body))
	if err != nil {
		return answer{}, fmt.Errorf("subimage: can't make the request: %w", err)
	}
	// With GetBody, HTTP/2 can repeat any request by itself, even one that isn't safe to
	// repeat.
	request.GetBody = nil
	request.Header = header.Clone()
	request.Header.Set("Authorization", "Bearer "+token)

	response, err := s.http.Do(request)
	if err != nil {
		if wasNeverSent(err) {
			return answer{}, err
		}
		return answer{}, op.failedAfterSending(err)
	}
	defer response.Body.Close()
	if notice, deprecated := readDeprecation(op.method+" "+op.template, response.Header); deprecated {
		s.deprecation(ctx, notice)
	}
	// The body is read here so that a connection lost halfway counts as a failed request,
	// and a create with a key is sent again instead of made twice.
	content, err := io.ReadAll(io.LimitReader(response.Body, longestBody+1))
	if err != nil {
		return answer{}, op.failedAfterSending(&url.Error{Op: "Read", URL: s.endpoint + op.template, Err: err})
	}
	if len(content) > longestBody {
		return answer{}, op.failedAfterSending(errors.New("subimage: the response is too long. Check that the endpoint is your tenant's address"))
	}
	mediaType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	accepted := response.StatusCode >= 200 && response.StatusCode < 300
	if accepted && op.canRead(mediaType, content) {
		return answer{mediaType, content}, nil
	}
	refusal := newError(response, content)
	if accepted || response.StatusCode >= http.StatusInternalServerError || refusal.isAboutAnEarlierTry() {
		return answer{}, op.failedAfterSending(refusal)
	}
	return answer{}, refusal
}

// canRead leaves out the web page of a proxy that answers 200.
func (o operation) canRead(mediaType string, body []byte) bool {
	switch o.accept {
	case "":
		return mediaType == "application/json"
	case "*/*":
		return len(body) == 0 || mediaType == "text/plain" || mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
	}
	return mediaType == o.accept
}

// failedAfterSending marks the error of a request that reached the API, unless the
// request changes nothing.
func (o operation) failedAfterSending(err error) error {
	if o.reads() {
		return err
	}
	return uncertain{err}
}

// isAboutAnEarlierTry reports whether an earlier try with the same key is still running,
// or stopped halfway.
func (e *Error) isAboutAnEarlierTry() bool {
	return e.Code == "idempotency_key_in_use" || e.Code == "idempotency_item_missing"
}

// nextTry returns how long to wait before the same request can work, and whether it can.
func nextTry(err error, repeatable bool, try int) (time.Duration, bool) {
	retry, retryAfter := false, time.Duration(0)
	if signIn, ok := errors.AsType[*SignInError](err); ok {
		retry, retryAfter = signIn.temporary, signIn.retryAfter
	} else if refusal, ok := errors.AsType[*Error](err); ok {
		retry = refusal.wasNotApplied() || repeatable && isTemporaryStatus(refusal.StatusCode)
		retryAfter = refusal.retryAfter
	} else {
		retry = isTemporary(err) && (repeatable || wasNeverSent(err))
	}
	if !retry || retryAfter > longestRetryAfter {
		return 0, false
	}
	wait := min(firstWait<<min(try, 10), longestWait)
	// A program can send many requests at once. Without the random part, those that fail
	// together would all come back together.
	wait = wait/2 + randv2.N(wait/2+1)
	return max(wait, retryAfter), true
}

// wasNotApplied reports whether the API refused the request before it changed anything,
// and will accept the same request later.
func (e *Error) wasNotApplied() bool {
	return e.StatusCode == http.StatusTooManyRequests || e.Code == "idempotency_key_in_use" || e.Code == "credential_secret_changing"
}

func isTemporaryStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// isTemporary leaves out the network errors that a wrong address causes, so that a typo
// fails at once.
func isTemporary(err error) bool {
	if _, ok := errors.AsType[*url.Error](err); !ok {
		return false
	}
	if dns, ok := errors.AsType[*net.DNSError](err); ok && dns.IsNotFound {
		return false
	}
	return !isUntrusted(err)
}

func isUntrusted(err error) bool {
	_, ok := errors.AsType[*tls.CertificateVerificationError](err)
	return ok
}

// wasNeverSent reports whether there was no connection to send the request on.
func wasNeverSent(err error) bool {
	network, ok := errors.AsType[*net.OpError](err)
	return ok && network.Op == "dial" || isUntrusted(err)
}

func parseRetryAfter(value string) time.Duration {
	if seconds, err := strconv.Atoi(value); err == nil {
		return max(0, time.Duration(seconds)*time.Second)
	}
	if at, err := http.ParseTime(value); err == nil {
		return max(0, time.Until(at))
	}
	return 0
}

func decode(answer answer, result any) error {
	switch result := result.(type) {
	case nil:
		return nil
	case *json.RawMessage:
		*result = answer.body
		return nil
	case *string:
		if answer.mediaType != "application/json" {
			*result = string(answer.body)
			return nil
		}
	}
	err := json.Unmarshal(answer.body, result)
	if _, ok := errors.AsType[*time.ParseError](err); ok {
		return json.Unmarshal(inUTC(answer.body), result)
	}
	return err
}
