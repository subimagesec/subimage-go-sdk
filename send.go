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
	"reflect"
	"regexp"
	"slices"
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
	// path is the address of the call, if the caller gave a whole one.
	path string
	// ids fill in the template in its order.
	ids []string
	// query has the parameters that are required, and params points to a struct that has
	// the others.
	query  map[string]string
	params any
	// accept is the media type of the answer, if it isn't JSON.
	accept string
	// textErrors are the statuses of the errors that the API sends as plain text. The
	// others are JSON.
	textErrors []int
	// isAnswer tells the answer of the API from other JSON, such as {"status": "ok"},
	// which would look like an item with empty fields. The result has the answer by then.
	isAnswer func(body []byte) bool
	// answerText is a text that is always in the answer: the ID of an item, or a message.
	answerText string
	// onlyReads marks a POST that changes nothing, so it's safe to repeat.
	onlyReads bool
	// takesScope and takesKey say which headers the operation supports.
	takesScope, takesKey bool
	// mayBeEmpty is for an operation whose answer has no field that is always there.
	mayBeEmpty bool
	// secrets are the ones in the body.
	secrets []string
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
	if op.path, err = op.target(); err != nil {
		return err
	}
	if target := reflect.ValueOf(result); result != nil && (target.Kind() != reflect.Pointer || target.IsNil()) {
		return errors.New("subimage: the result must be a pointer to a value")
	}
	var content []byte
	if body != nil {
		if content, op.secrets, err = encode(body); err != nil {
			return fmt.Errorf("subimage: can't write the request as JSON: %w", err)
		}
		header.Set("Content-Type", "application/json")
	}
	answer, err := s.repeat(ctx, op, header, content, retries)
	if err != nil {
		return err
	}
	if err := decode(answer.body, result); err != nil {
		// The error can quote the response.
		return op.failedAfterSending(fmt.Errorf("subimage: can't read the response of %s %s: %s", op.method, op.template, redact(err.Error(), op.secrets)))
	}
	if op.isAnswer != nil && !op.isAnswer(answer.body) {
		return op.failedAfterSending(notFromTheAPI(answer.status))
	}
	return nil
}

type answer struct {
	status int
	body   []byte
}

func (s *sender) settings(op operation, options []RequestOption) (http.Header, int, error) {
	settings := requestSettings{maxRetries: s.maxRetries}
	for _, option := range options {
		// A nil is easy to pass to a method that has no parameters.
		if option != nil {
			option.applyToRequest(&settings)
		}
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
		if !keyForm.MatchString(*key) {
			return nil, 0, errors.New("subimage: an idempotency key has 16 to 255 letters, digits, and symbols, without spaces")
		}
		header.Set("Idempotency-Key", *key)
	} else if op.takesKey && !op.leavesKeyUnset {
		header.Set("Idempotency-Key", rand.Text())
	}
	if scope := settings.scope; scope != nil {
		if !op.takesScope {
			return nil, 0, fmt.Errorf("subimage: %s %s doesn't support WithScope", op.method, op.template)
		}
		// HTTP drops spaces around a value, and without a scope the API shows everything.
		if strings.TrimSpace(*scope) == "" {
			return nil, 0, errors.New("subimage: the ID of the scope is empty")
		}
		header.Set("X-Scope-Id", *scope)
	}
	return header, settings.maxRetries, nil
}

var keyForm = regexp.MustCompile(`^[!-~]{16,255}$`)

func (o operation) isRepeatable(header http.Header) bool {
	return o.reads() || o.method == http.MethodPut || o.method == http.MethodDelete || header.Get("Idempotency-Key") != ""
}

func (s *sender) repeat(ctx context.Context, op operation, header http.Header, body []byte, retries int) (*answer, error) {
	repeatable := op.isRepeatable(header)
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
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%w while waiting to try again after: %w", ctx.Err(), err)
		case <-time.After(wait):
		}
	}
}

func (s *sender) send(ctx context.Context, op operation, header http.Header, body []byte) (*answer, error) {
	token, err := s.tokens.get(ctx)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, op.method, s.endpoint+op.path, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("subimage: can't make the request: %w", err)
	}
	// HTTP/2 can repeat a request by itself, even one that isn't safe to repeat, if it has
	// no body or a GetBody function.
	request.GetBody = nil
	if len(body) == 0 && !op.isRepeatable(header) {
		request.Body = io.NopCloser(bytes.NewReader(nil))
	}
	request.Header = header.Clone()
	request.Header.Set("Authorization", "Bearer "+token)

	response, err := s.http.Do(request)
	if err != nil {
		// A context can end with any error as its cause, also with one that looks as if
		// there was no connection.
		if wasNeverSent(err) && ctx.Err() == nil {
			return nil, err
		}
		return nil, op.failedAfterSending(err)
	}
	defer response.Body.Close()
	accepted := response.StatusCode >= 200 && response.StatusCode < 300
	// The body is read here so that a connection lost halfway counts as a failed request,
	// and a create with a key is sent again instead of made twice.
	content, err := io.ReadAll(io.LimitReader(response.Body, longestBody+1))
	// This comes after the body, because a handler that makes a call can need the
	// connection.
	if notice, deprecated := readDeprecation(op.method+" "+op.template, response.Header); deprecated {
		s.deprecation(ctx, notice)
	}
	// Half of a refusal still has a status and a Retry-After.
	if err != nil && accepted {
		failure := &url.Error{Op: "Read", URL: s.endpoint + op.template, Err: err}
		if op.reads() && failure.Timeout() {
			return nil, tooSlow{failure}
		}
		return nil, op.failedAfterSending(failure)
	}
	if len(content) > longestBody {
		return nil, op.failedAfterSending(errors.New("subimage: the response is too long. Check that the endpoint is your tenant's address"))
	}
	mediaType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if accepted && op.canRead(mediaType, content) {
		return &answer{response.StatusCode, content}, nil
	}
	var refusal *Error
	if text := strings.TrimSpace(string(content)); text != "" && mediaType == "text/plain" && slices.Contains(op.textErrors, response.StatusCode) {
		refusal = &Error{StatusCode: response.StatusCode, Message: redact(text, op.secrets), isText: true}
	} else {
		refusal = newError(response, content, op.secrets)
	}
	if response.StatusCode < 400 || response.StatusCode >= 500 || refusal.isAboutAnEarlierTry() {
		return nil, op.failedAfterSending(refusal)
	}
	return nil, refusal
}

// tooSlow is the error of a read whose response began and then took too long. Such a
// response can be a large one, and the next try would start it again from the beginning.
type tooSlow struct{ error }

func (e tooSlow) Unwrap() error { return e.error }

// canRead leaves out the web page of a proxy that answers 200.
func (o operation) canRead(mediaType string, body []byte) bool {
	switch o.accept {
	case "":
		return mediaType == "application/json"
	case "*/*":
		return len(body) == 0 || mediaType != "text/html"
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
	if _, ok := errors.AsType[tooSlow](err); ok {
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

func decode(body []byte, result any) error {
	switch result := result.(type) {
	case nil:
		return nil
	case *json.RawMessage:
		*result = body
		return nil
	case *string:
		*result = string(body)
		return nil
	}
	return unmarshal(body, result)
}

// unmarshal is json.Unmarshal, except that it doesn't round a large number in a value of
// type any.
func unmarshal(raw []byte, value any) error {
	if !json.Valid(raw) {
		return json.Unmarshal(raw, value)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	return decoder.Decode(value)
}
