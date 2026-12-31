package subimage

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Use these with [errors.Is].
var (
	// ErrNotFound means that the item doesn't exist. It doesn't match a 404 from
	// something other than the API, such as a proxy, or from a tenant whose version of
	// Subimage doesn't have the operation. The exception is GetLog: the API answers with a
	// text there, so a 404 with any text matches.
	ErrNotFound = errors.New("subimage: not found")
	// ErrRevisionConflict means that somebody changed the item after you read the
	// revision that you expected. Read the item again.
	ErrRevisionConflict = errors.New("subimage: the item has changed")
	// ErrRetired means that Subimage removed the operation. Upgrade the SDK.
	ErrRetired = errors.New("subimage: the operation was removed")
	// ErrSecretLost means that a create worked, but that its response was lost, and a
	// repeated create doesn't return the secret. The call returns the item too. Make a new
	// secret for it, or delete it.
	ErrSecretLost = errors.New("subimage: the item was created, but its secret was lost. Make a new secret, or delete the item")
)

// Error is a refusal from the Subimage API.
type Error struct {
	StatusCode int
	// Code is the API's stable name for the error. It's empty when something other than
	// the API answered, such as a proxy, and when the API has only a text, as for a log
	// that doesn't exist.
	Code    string
	Message string
	// Fields says which values in the request are wrong.
	Fields []FieldError
	// Details is what else the API said, as a JSON object. It isn't part of the error's
	// text, because it can name your assets, and errors end up in logs.
	Details json.RawMessage `json:"-"`
	// Replacement is the operation to use instead of one that Subimage removed.
	Replacement string

	retryAfter time.Duration
	// isText marks an error that the API sends as plain text, which has no code.
	isText bool
}

// FieldError says what is wrong with one value in a request.
type FieldError struct {
	// Path leads to the value, such as body.clusters.0.name.
	Path    string
	Message string
}

func (e *Error) Error() string {
	var text strings.Builder
	fmt.Fprintf(&text, "%s (HTTP %d", e.Message, e.StatusCode)
	if e.Code != "" {
		fmt.Fprintf(&text, ", %s", e.Code)
	}
	text.WriteString(")")
	if e.Is(ErrRetired) {
		text.WriteString("\nThis version of the Subimage SDK is too old for your tenant. Upgrade it.")
	}
	for _, field := range e.Fields {
		fmt.Fprintf(&text, "\n- %s: %s", field.Path, field.Message)
	}
	return text.String()
}

// Is reports whether the refusal is what target, such as [ErrNotFound], stands for.
func (e *Error) Is(target error) bool {
	switch target {
	case ErrNotFound:
		return e.StatusCode == http.StatusNotFound && (e.Code != "" || e.isText)
	case ErrRevisionConflict:
		return e.Code == "configuration_changed" || e.Code == "credential_changed"
	case ErrRetired:
		return e.Code == "endpoint_retired"
	}
	return false
}

// uncertain is an error of a request that may have changed something.
type uncertain struct{ error }

func (e uncertain) Unwrap() error { return e.error }

// MayHaveApplied reports whether Subimage may have made a change although the call for it
// failed, for example because the connection was lost. Check before you try again.
func MayHaveApplied(err error) bool {
	_, ok := errors.AsType[uncertain](err)
	return ok
}

// newError reads a refusal. The API doesn't repeat the secrets of a request, but if it
// does by mistake, they must not end up in a log.
func newError(response *http.Response, body []byte, secrets []string) *Error {
	retryAfter := parseRetryAfter(response.Header.Get("Retry-After"))
	var envelope struct {
		Success *bool           `json:"success"`
		Error   string          `json:"error"`
		Message string          `json:"message"`
		Details json.RawMessage `json:"details"`
	}
	// Gateways answer in JSON too. Only the API says "success": false.
	if err := json.Unmarshal(body, &envelope); err != nil || envelope.Error == "" || envelope.Success == nil || *envelope.Success {
		refusal := notFromTheAPI(response.StatusCode)
		refusal.retryAfter = retryAfter
		return refusal
	}
	refusal := &Error{StatusCode: response.StatusCode, Code: envelope.Error, Message: redact(envelope.Message, secrets), retryAfter: retryAfter}
	refusal.readDetails(envelope.Details, secrets)
	return refusal
}

func notFromTheAPI(status int) *Error {
	message := "The endpoint didn't answer as the Subimage API does. Check that it's your tenant's address"
	if status == http.StatusNotFound || status < 300 {
		message += ". If it is, your tenant needs a newer version of Subimage"
	}
	return &Error{StatusCode: status, Message: message}
}

func (e *Error) readDetails(raw json.RawMessage, secrets []string) {
	var details map[string]any
	if unmarshal(raw, &details) != nil || details == nil {
		return
	}
	for _, key := range []string{"errors", "validation_errors"} {
		found, _ := details[key].([]any)
		for _, item := range found {
			field, _ := item.(map[string]any)
			location, _ := field["loc"].([]any)
			// This is the value that was sent, which can be a secret.
			delete(field, "input")
			message, _ := field["msg"].(string)
			if message == "" {
				continue
			}
			path := make([]string, len(location))
			for i, part := range location {
				path[i] = fmt.Sprint(part)
			}
			e.Fields = append(e.Fields, FieldError{Path: strings.Join(path, "."), Message: message})
		}
	}
	replacement, _ := details["replacement"].(string)
	e.Replacement = redact(replacement, secrets)
	for i, field := range e.Fields {
		e.Fields[i] = FieldError{Path: redact(field.Path, secrets), Message: redact(field.Message, secrets)}
	}
	e.Details, _ = json.Marshal(redactAll(details, secrets))
}

func redact(text string, secrets []string) string {
	// One secret can be a part of another.
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, redacted)
		}
	}
	return text
}

// redactAll is redact for each text in a JSON value.
func redactAll(value any, secrets []string) any {
	switch value := value.(type) {
	case string:
		return redact(value, secrets)
	case []any:
		for i := range value {
			value[i] = redactAll(value[i], secrets)
		}
	case map[string]any:
		safe := make(map[string]any, len(value))
		for key, item := range value {
			safe[redact(key, secrets)] = redactAll(item, secrets)
		}
		return safe
	}
	return value
}
