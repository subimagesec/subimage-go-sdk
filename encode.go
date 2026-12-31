package subimage

import (
	"encoding"
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
)

// encode writes a request body as encoding/json does, except that it sends the value of a
// Secret.
func encode(body any) ([]byte, error) {
	return json.Marshal(sendable(reflect.ValueOf(body)))
}

// sendable copies a value into maps, slices, and values that hold no Secret.
func sendable(value reflect.Value) any {
	if !value.IsValid() || value.Kind() == reflect.Pointer && value.IsNil() {
		return nil
	}
	switch special := value.Interface().(type) {
	case Secret:
		return special.Reveal()
	case interface{ sendable() any }:
		return sendable(reflect.ValueOf(special.sendable()))
	case *Secret:
		return special.Reveal()
	case json.Marshaler, encoding.TextMarshaler:
		return special
	}
	switch value.Kind() {
	case reflect.Pointer, reflect.Interface:
		return sendable(value.Elem())
	case reflect.Slice, reflect.Array:
		if value.Type().Elem().Kind() == reflect.Uint8 || value.Kind() == reflect.Slice && value.IsNil() {
			return value.Interface()
		}
		items := make([]any, value.Len())
		for i := range items {
			items[i] = sendable(value.Index(i))
		}
		return items
	case reflect.Map:
		if value.IsNil() || value.Type().Key().Kind() != reflect.String {
			return value.Interface()
		}
		entries := make(map[string]any, value.Len())
		for key, entry := range value.Seq2() {
			entries[key.String()] = sendable(entry)
		}
		return entries
	case reflect.Struct:
		fields := map[string]any{}
		addFields(fields, value)
		return fields
	}
	return value.Interface()
}

func addFields(fields map[string]any, structure reflect.Value) {
	for field, value := range structure.Fields() {
		tag := field.Tag.Get("json")
		name, options, _ := strings.Cut(tag, ",")
		if field.Anonymous && name == "" {
			if value = reflect.Indirect(value); value.IsValid() {
				addFields(fields, value)
			}
			continue
		}
		if !field.IsExported() || tag == "-" {
			continue
		}
		if name == "" {
			name = field.Name
		}
		content := sendable(value)
		for option := range strings.SplitSeq(options, ",") {
			switch {
			case option == "omitzero" && isZero(value), option == "omitempty" && isEmpty(value):
				name = ""
			case option == "string":
				text, _ := json.Marshal(content)
				content = string(text)
			}
		}
		if name != "" {
			fields[name] = content
		}
	}
}

func isZero(value reflect.Value) bool {
	if value.IsZero() {
		return true
	}
	zeroer, ok := value.Interface().(interface{ IsZero() bool })
	return ok && zeroer.IsZero()
}

func isEmpty(value reflect.Value) bool {
	switch value.Kind() {
	case reflect.Array, reflect.Map, reflect.Slice, reflect.String:
		return value.Len() == 0
	case reflect.Struct:
		return false
	}
	return value.IsZero()
}

var zoneless = regexp.MustCompile(`"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?"`)

// inUTC adds the zone to each time that has none.
func inUTC(body []byte) []byte {
	return zoneless.ReplaceAllFunc(body, func(match []byte) []byte {
		return append(match[:len(match)-1:len(match)-1], `Z"`...)
	})
}
