package subimage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// call calls an operation that returns a JSON object.
func call[T any](ctx context.Context, s *sender, op operation, body any, options []RequestOption) (*T, error) {
	result := new(T)
	op.isAnswer = func(body []byte) bool {
		if op.answerText != "" {
			return hasText(body, op)
		}
		return hasFieldOf(reflect.TypeFor[T](), body) || op.mayBeEmpty && isEmpty(body)
	}
	if err := s.do(ctx, op, body, result, options); err != nil {
		return nil, err
	}
	return result, nil
}

// tell calls an operation that only answers with a message.
func tell(ctx context.Context, s *sender, op operation, body any, options []RequestOption) error {
	op.isAnswer = func(body []byte) bool { return hasText(body, op) }
	return s.do(ctx, op, body, nil, options)
}

func hasText(body []byte, op operation) bool { return kindOf(body, op.answerText) != "" }

func isEmpty(body []byte) bool {
	var fields map[string]json.RawMessage
	return json.Unmarshal(body, &fields) == nil && fields != nil && len(fields) == 0
}

// hasFieldOf reports whether a JSON object has a field of a struct.
func hasFieldOf(structure reflect.Type, body []byte) bool {
	return slices.ContainsFunc(reflect.VisibleFields(structure), func(field reflect.StructField) bool {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		return name != "" && hasField(body, name)
	})
}

var parameter = regexp.MustCompile(`\{([a-z_]+)\}`)

// target returns the path and the query of a request.
func (o operation) target() (string, error) {
	if o.path != "" {
		return o.path, nil
	}
	var err error
	ids := o.ids
	path := parameter.ReplaceAllStringFunc(o.template, func(name string) string {
		id := ids[0]
		ids = ids[1:]
		// A path with one of these leads to another operation.
		if id == "" || id == "." || id == ".." {
			err = errors.Join(err, fmt.Errorf("subimage: %q isn't a valid %s", id, name[1:len(name)-1]))
		}
		return url.PathEscape(id)
	})
	query := queryOf(o.params)
	for name, value := range o.query {
		query.Set(name, value)
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return path, err
}

// queryOf reads the fields of a pointer to a struct that have a query tag. It leaves out
// the ones that aren't set.
func queryOf(params any) url.Values {
	query := url.Values{}
	structure := reflect.ValueOf(params)
	if !structure.IsValid() || structure.IsNil() {
		return query
	}
	for field, value := range structure.Elem().Fields() {
		if value.IsZero() {
			continue
		}
		name := field.Tag.Get("query")
		if value.Kind() == reflect.Slice {
			for i := range value.Len() {
				query.Add(name, queryText(value.Index(i)))
			}
			continue
		}
		query.Set(name, queryText(reflect.Indirect(value)))
	}
	return query
}

func queryText(value reflect.Value) string {
	if at, ok := value.Interface().(time.Time); ok {
		return at.Format(time.RFC3339Nano)
	}
	switch value.Kind() {
	case reflect.Int:
		return strconv.FormatInt(value.Int(), 10)
	case reflect.Bool:
		return strconv.FormatBool(value.Bool())
	}
	return value.String()
}

func isNull(raw json.RawMessage) bool { return len(raw) == 0 || string(raw) == "null" }

// kindOf returns a property that is a text, such as the one that names the variant of a
// value. It returns nothing for a value without one.
func kindOf(raw json.RawMessage, property string) string {
	var fields map[string]json.RawMessage
	var kind string
	_ = json.Unmarshal(raw, &fields)
	_ = json.Unmarshal(fields[property], &kind)
	return kind
}

func hasField(raw json.RawMessage, property string) bool {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	_, ok := fields[property]
	return ok
}

// ownFieldOf returns which of the fields a JSON object has. Each belongs to one variant of
// a value, so an object with several of them is a variant that the SDK doesn't know.
func ownFieldOf(raw json.RawMessage, fields ...string) string {
	own := slices.DeleteFunc(fields, func(field string) bool { return !hasField(raw, field) })
	if len(own) != 1 {
		return ""
	}
	return own[0]
}

func readVariants[T any](raws []json.RawMessage, read func(json.RawMessage) (T, error)) ([]T, error) {
	if raws == nil {
		return nil, nil
	}
	variants := make([]T, len(raws))
	for i, raw := range raws {
		var err error
		if variants[i], err = read(raw); err != nil {
			return nil, err
		}
	}
	return variants, nil
}
