package subimage

import (
	"cmp"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"unsafe"
)

// encode writes a request body as encoding/json does, except that it sends the value of a
// Secret. It also returns these values.
func encode(body any) (content []byte, secrets []string, err error) {
	walk := walk{path: map[visit]bool{}}
	sendable := walk.sendable(reflect.ValueOf(body))
	if walk.err != nil {
		return nil, nil, walk.err
	}
	content, err = json.Marshal(sendable)
	return content, walk.secrets, err
}

// walk goes through a request body to find its secrets.
type walk struct {
	// path holds what the walk is inside of, to notice a value that contains itself.
	path    map[visit]bool
	secrets []string
	err     error
}

type visit struct {
	address unsafe.Pointer
	kind    reflect.Type
	length  int
}

// enter returns false for a value that the walk is inside of already. Call leave after it.
func (w *walk) enter(value reflect.Value) (leave func(), entered bool) {
	here := visit{address: value.UnsafePointer(), kind: value.Type()}
	if value.Kind() == reflect.Slice {
		here.length = value.Len()
	}
	if w.path[here] {
		return nil, false
	}
	w.path[here] = true
	return func() { delete(w.path, here) }, true
}

// sendable copies a value into maps and slices that hold the value of each Secret. What
// can't hold one stays as it is, for encoding/json to write.
func (w *walk) sendable(value reflect.Value) any {
	if value.Kind() == reflect.Interface {
		value = value.Elem()
	}
	if !value.IsValid() || isNil(value) {
		return nil
	}
	switch special := value.Interface().(type) {
	case Secret:
		w.secrets = append(w.secrets, special.Reveal())
		return special.Reveal()
	case *Secret:
		return w.sendable(value.Elem())
	case interface{ sendable() any }:
		return w.sendable(reflect.ValueOf(special.sendable()))
	case json.Marshaler, encoding.TextMarshaler:
		return special
	}
	switch value.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice:
		leave, entered := w.enter(value)
		if !entered {
			w.err = errors.New("the value contains itself")
			return nil
		}
		defer leave()
	}
	switch value.Kind() {
	case reflect.Pointer:
		return w.sendable(value.Elem())
	case reflect.Slice, reflect.Array:
		if value.Type().Elem().Kind() == reflect.Uint8 {
			break
		}
		items := make([]any, value.Len())
		for i := range items {
			items[i] = w.sendable(value.Index(i))
		}
		return items
	case reflect.Map:
		entries := reflect.MakeMap(reflect.MapOf(value.Type().Key(), reflect.TypeFor[any]()))
		for key, entry := range value.Seq2() {
			content := w.sendable(entry)
			entries.SetMapIndex(key, reflect.ValueOf(&content).Elem())
		}
		return entries.Interface()
	case reflect.Struct:
		if isOurs(value.Type()) {
			return w.fields(value)
		}
		if w.holdsSecret(value) {
			w.err = fmt.Errorf("%s holds a Secret, which only a map or a type of this package can send. Use its Reveal method", value.Type())
			return nil
		}
	}
	if value.CanAddr() {
		// The type can have a MarshalJSON method that needs a pointer.
		return value.Addr().Interface()
	}
	return value.Interface()
}

func isOurs(t reflect.Type) bool { return t.PkgPath() == reflect.TypeFor[Secret]().PkgPath() }

// fields copies a struct of this package. An empty list or map that the API needs is sent
// as such, and not as null.
func (w *walk) fields(structure reflect.Value) map[string]any {
	fields := map[string]any{}
	for field, value := range structure.Fields() {
		name, options, _ := strings.Cut(field.Tag.Get("json"), ",")
		name = cmp.Or(name, field.Name)
		switch {
		case !field.IsExported() || name == "-" || options == "omitzero" && isZero(value):
		case value.Kind() == reflect.Slice && value.IsNil():
			fields[name] = []any{}
		case value.Kind() == reflect.Map && value.IsNil():
			fields[name] = map[string]any{}
		default:
			fields[name] = w.sendable(value)
		}
	}
	return fields
}

func isZero(value reflect.Value) bool {
	switch value.Kind() {
	case reflect.Interface:
		// An empty secret is a mistake that the API must see.
		return isNil(value) || isNil(value.Elem())
	case reflect.Pointer:
		return value.IsNil()
	}
	zeroer, ok := value.Interface().(interface{ IsZero() bool })
	return value.IsZero() || ok && zeroer.IsZero()
}

func isNil(value reflect.Value) bool {
	switch value.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice:
		return value.IsNil()
	}
	return false
}

// holdsSecret reports whether encoding/json would write a Secret for the value.
func (w *walk) holdsSecret(value reflect.Value) bool {
	if value.Type() == reflect.TypeFor[Secret]() {
		return true
	}
	if isNil(value) {
		return false
	}
	switch value.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice:
		leave, entered := w.enter(value)
		if !entered {
			return false
		}
		defer leave()
	}
	switch value.Kind() {
	case reflect.Pointer, reflect.Interface:
		return w.holdsSecret(value.Elem())
	case reflect.Slice, reflect.Array:
		if value.Type().Elem().Kind() == reflect.Uint8 {
			return false
		}
		for i := range value.Len() {
			if w.holdsSecret(value.Index(i)) {
				return true
			}
		}
	case reflect.Map:
		for _, entry := range value.Seq2() {
			if w.holdsSecret(entry) {
				return true
			}
		}
	case reflect.Struct:
		for field, content := range value.Fields() {
			if (field.IsExported() || field.Anonymous) && field.Tag.Get("json") != "-" && w.holdsSecret(content) {
				return true
			}
		}
	}
	return false
}
