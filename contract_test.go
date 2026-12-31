package subimage_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/subimagesec/subimage-go-sdk"
)

// These tests call every method of every service, and compare what it sends and what it
// returns with the API's specification. They read the specification by themselves, so a
// mistake in the generator can't hide in them.

type object = map[string]any

type endpoint struct {
	service, method string // In the SDK.
	verb, path      string
	specification   object
}

func (e endpoint) name() string { return e.service + "." + e.method }

type contract struct {
	schemas   object
	endpoints []endpoint
}

func readContract(t *testing.T) contract {
	t.Helper()
	raw, err := os.ReadFile("api/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var document object
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	names, err := os.ReadFile("api/names.txt")
	if err != nil {
		t.Fatal(err)
	}
	methods := map[string][2]string{}
	_, section, _ := strings.Cut(string(names), "\n[operations]\n")
	section, _, _ = strings.Cut(section, "\n[")
	for line := range strings.Lines(section) {
		if words := strings.Fields(line); len(words) > 1 && !strings.HasPrefix(line, "#") {
			service, method, _ := strings.Cut(words[0], ".")
			methods[words[1]] = [2]string{service, method}
		}
	}
	found := contract{schemas: document["components"].(object)["schemas"].(object)}
	for path, operations := range document["paths"].(object) {
		for verb, specification := range operations.(object) {
			method := methods[specification.(object)["operationId"].(string)]
			found.endpoints = append(found.endpoints, endpoint{method[0], method[1], strings.ToUpper(verb), path, specification.(object)})
		}
	}
	slices.SortFunc(found.endpoints, func(a, b endpoint) int { return strings.Compare(a.name(), b.name()) })
	return found
}

func (c contract) resolve(schema object) object {
	if reference, ok := schema["$ref"].(string); ok {
		return c.schemas[strings.TrimPrefix(reference, "#/components/schemas/")].(object)
	}
	return schema
}

func variants(schema object) []object {
	var found []object
	for _, key := range []string{"anyOf", "oneOf"} {
		list, _ := schema[key].([]any)
		for _, variant := range list {
			found = append(found, variant.(object))
		}
	}
	return found
}

func (c contract) canBeNull(schema object) bool {
	return schema["type"] == "null" || slices.ContainsFunc(variants(schema), c.canBeNull)
}

func isRequired(schema object, property string) bool {
	required, _ := schema["required"].([]any)
	return slices.Contains(required, any(property))
}

// example returns a value that fits the schema. A full one has every property, and
// another one has only what must be there, with null where that is allowed. A list has an
// item of each variant. inside has the schemas around this one, because some contain
// themselves.
func (c contract) example(schema object, full bool, inside ...any) any {
	if reference := schema["$ref"]; reference != nil {
		full = full && !slices.Contains(inside, reference)
		inside = append(slices.Clone(inside), reference)
		schema = c.resolve(schema)
	}
	if !full && c.canBeNull(schema) {
		return nil
	}
	if options := variants(schema); len(options) > 0 {
		return c.example(options[0], full, inside...)
	}
	if constant, ok := schema["const"]; ok {
		return constant
	}
	if values, ok := schema["enum"].([]any); ok {
		return values[len(values)-1]
	}
	switch schema["type"] {
	case "string":
		switch schema["format"] {
		case "date-time":
			return "2026-12-31T10:20:30.123456Z"
		case "date":
			return "2026-12-31"
		}
		return "text of " + fmt.Sprint(schema["title"])
	case "integer":
		return 7.0
	case "number":
		return 0.75
	case "boolean":
		return true
	case "array":
		if !full {
			return []any{}
		}
		items := schema["items"].(object)
		options := variants(items)
		if len(options) == 0 {
			options = []object{items}
		}
		var list []any
		for _, option := range options {
			list = append(list, c.example(option, full, inside...))
		}
		return list
	case "object":
		properties, _ := schema["properties"].(object)
		result := object{}
		for name, property := range properties {
			if (full || isRequired(schema, name)) && property.(object)["deprecated"] != true {
				result[name] = c.example(property.(object), full, inside...)
			}
		}
		if values, ok := schema["additionalProperties"].(object); ok && full {
			result["key"] = c.example(values, full, inside...)
		} else if properties == nil && full {
			result["key"] = object{"nested": []any{"text", 1.5, nil}}
		}
		return result
	}
	return "anything"
}

// problems says where a value doesn't fit the schema.
func (c contract) problems(schema object, value any, path string) []string {
	schema = c.resolve(schema)
	if options := variants(schema); len(options) > 0 {
		var all []string
		for _, option := range options {
			found := c.problems(option, value, path)
			if len(found) == 0 {
				return nil
			}
			all = append(all, found...)
		}
		return all
	}
	kinds := map[string]string{"string": "string", "integer": "float64", "number": "float64", "boolean": "bool", "array": "[]interface {}", "object": "map[string]interface {}", "null": "<nil>"}
	if want, ok := schema["type"].(string); ok && fmt.Sprintf("%T", value) != kinds[want] {
		return []string{fmt.Sprintf("%s is %v, want a value of type %s", path, value, want)}
	}
	if constant, ok := schema["const"]; ok && value != constant {
		return []string{fmt.Sprintf("%s is %v, want %v", path, value, constant)}
	}
	var found []string
	switch value := value.(type) {
	case []any:
		for _, item := range value {
			found = append(found, c.problems(schema["items"].(object), item, path+"[]")...)
		}
	case object:
		properties, isStructure := schema["properties"].(object)
		for name, property := range properties {
			content, ok := value[name]
			if ok {
				found = append(found, c.problems(property.(object), content, path+"."+name)...)
			} else if isRequired(schema, name) {
				found = append(found, path+"."+name+" is missing")
			}
		}
		for name := range value {
			if _, ok := properties[name]; isStructure && !ok {
				found = append(found, path+"."+name+" isn't in the API")
			}
		}
	}
	return found
}

// missing returns the properties that a full request should have but doesn't.
func (c contract) missing(schema object, value any, path string) []string {
	schema = c.resolve(schema)
	var found []string
	for _, option := range variants(schema) {
		if len(c.problems(option, value, path)) == 0 {
			found = append(found, c.missing(option, value, path)...)
		}
	}
	switch value := value.(type) {
	case []any:
		for _, item := range value {
			if items, ok := schema["items"].(object); ok {
				found = append(found, c.missing(items, item, path+"[]")...)
			}
		}
	case object:
		properties, _ := schema["properties"].(object)
		for name, property := range properties {
			if content, ok := value[name]; ok {
				found = append(found, c.missing(property.(object), content, path+"."+name)...)
			} else {
				found = append(found, path+"."+name)
			}
		}
	}
	return found
}

// fill sets every field of the parameters of a method.
func fill(t *testing.T, value reflect.Value) {
	t.Helper()
	switch value.Interface().(type) {
	case time.Time:
		value.Set(reflect.ValueOf(time.Date(2026, 12, 31, 10, 20, 30, 0, time.UTC)))
		return
	case subimage.Nullable[string]:
		value.Set(reflect.ValueOf(subimage.Value("text")))
		return
	case subimage.Nullable[map[string]string]:
		value.Set(reflect.ValueOf(subimage.Value(map[string]string{"key": "text"})))
		return
	case subimage.Nullable[map[string]any]:
		value.Set(reflect.ValueOf(subimage.Value(map[string]any{"key": "text"})))
		return
	}
	switch value.Kind() {
	case reflect.String:
		value.SetString("text")
	case reflect.Int, reflect.Int64:
		value.SetInt(7)
	case reflect.Float64:
		value.SetFloat(0.75)
	case reflect.Bool:
		value.SetBool(true)
	case reflect.Pointer:
		value.Set(reflect.New(value.Type().Elem()))
		fill(t, value.Elem())
	case reflect.Slice:
		value.Set(reflect.MakeSlice(value.Type(), 1, 1))
		fill(t, value.Index(0))
	case reflect.Map:
		item := reflect.New(value.Type().Elem()).Elem()
		fill(t, item)
		value.Set(reflect.MakeMap(value.Type()))
		value.SetMapIndex(reflect.ValueOf("key"), item)
	case reflect.Struct:
		for _, field := range value.Fields() {
			fill(t, field)
		}
	case reflect.Interface:
		for _, candidate := range []any{subimage.NewSecret("text"), &subimage.EKSClusterTarget{ARN: "text"}, "text"} {
			if reflect.TypeOf(candidate).AssignableTo(value.Type()) {
				value.Set(reflect.ValueOf(candidate))
				return
			}
		}
		t.Fatalf("no example for %s", value.Type())
	default:
		t.Fatalf("no example for %s", value.Type())
	}
}

// callMethod calls the method that a caller uses for the endpoint. A list has a method for
// one page. An ID has every character that a path can't hold.
func callMethod(t *testing.T, client *subimage.Client, e endpoint, arguments string, options ...subimage.RequestOption) (any, error) {
	t.Helper()
	name := e.method
	if strings.HasPrefix(name, "List") {
		name += "Page"
	}
	service := reflect.ValueOf(client).Elem().FieldByName(e.service)
	if !service.IsValid() {
		t.Fatalf("the client has no %s", e.service)
	}
	method := service.MethodByName(name)
	if !method.IsValid() {
		t.Fatalf("%s has no %s", e.service, name)
	}
	values := []reflect.Value{reflect.ValueOf(t.Context())}
	for i := 1; i < method.Type().NumIn()-1; i++ {
		argument := reflect.New(method.Type().In(i)).Elem()
		switch {
		case argument.Kind() == reflect.String:
			argument.SetString(fmt.Sprintf("id %d/ü?#%%", i))
		case arguments == "full":
			fill(t, argument)
		}
		values = append(values, argument)
	}
	for _, option := range options {
		values = append(values, reflect.ValueOf(option))
	}
	results := method.Call(values)
	err, _ := results[len(results)-1].Interface().(error)
	if len(results) == 1 {
		return nil, err
	}
	return results[0].Interface(), err
}

func (e endpoint) parameters(in string) []object {
	var found []object
	all, _ := e.specification["parameters"].([]any)
	for _, parameter := range all {
		if parameter.(object)["in"] == in {
			found = append(found, parameter.(object))
		}
	}
	return found
}

func (e endpoint) takes(header string) bool {
	return slices.ContainsFunc(e.parameters("header"), func(p object) bool { return p["name"] == header })
}

// response returns the status, the media type, and the schema of a success.
func (e endpoint) response() (int, string, object) {
	for status, response := range e.specification["responses"].(object) {
		if strings.HasPrefix(status, "2") {
			for mediaType, content := range response.(object)["content"].(object) {
				schema, _ := content.(object)["schema"].(object)
				var number int
				_, _ = fmt.Sscan(status, &number)
				return number, mediaType, schema
			}
		}
	}
	return 0, "", nil
}

// answerWith answers with an example of what the specification promises.
func (c contract) answerWith(e endpoint, full bool) (http.HandlerFunc, string) {
	status, mediaType, schema := e.response()
	if schema["$ref"] == "#/components/schemas/InventoryPage" {
		schema = c.inventoryPage(e)
	}
	body := "a log\n"
	if mediaType != "text/plain" {
		raw, _ := json.Marshal(c.example(schema, full))
		body = string(raw)
	}
	return answer(status, body, "Content-Type", mediaType), body
}

// inventoryPage narrows the page of every kind of item to the one of the endpoint, which
// only the path says.
func (c contract) inventoryPage(e endpoint) object {
	page := maps.Clone(c.schemas["InventoryPage"].(object))
	properties := maps.Clone(page["properties"].(object))
	items := properties["items"].(object)["items"].(object)["anyOf"].([]any)
	path := strings.ReplaceAll(strings.TrimPrefix(e.path, "/api/inventory/"), "-", "")
	path = map[string]string{"useraccounts": "account", "coderepositories": "coderepository", "containerregistries": "containerregistry"}[path]
	if path == "" {
		path = strings.TrimSuffix(strings.TrimPrefix(e.path, "/api/inventory/"), "s")
	}
	for _, item := range items {
		if strings.ToLower(item.(object)["$ref"].(string)) == "#/components/schemas/"+path+"result" {
			properties["items"] = object{"type": "array", "items": item}
		}
	}
	page["properties"] = properties
	return page
}

func TestEveryMethodSendsWhatTheAPIReads(t *testing.T) {
	contract := readContract(t)
	for _, e := range contract.endpoints {
		t.Run(e.name(), func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				reply, _ := contract.answerWith(e, true)
				tenant := newTenant(t, reply)

				if _, err := callMethod(t, tenant.client(t), e, "full"); err != nil {
					t.Fatal(err)
				}

				sent := tenant.received()[0]
				if sent.method != e.verb {
					t.Errorf("method = %s, want %s", sent.method, e.verb)
				}
				wantPath, count := e.path, 0
				for strings.Contains(wantPath, "{") {
					count++
					start, end := strings.Index(wantPath, "{"), strings.Index(wantPath, "}")
					wantPath = wantPath[:start] + fmt.Sprintf("id%%20%d%%2F%%C3%%BC%%3F%%23%%25", count) + wantPath[end+1:]
				}
				if sent.path != wantPath {
					t.Errorf("path = %s, want %s", sent.path, wantPath)
				}
				query, err := url.ParseQuery(sent.query)
				if err != nil {
					t.Fatal(err)
				}
				var wantQuery []string
				for _, parameter := range e.parameters("query") {
					wantQuery = append(wantQuery, parameter["name"].(string))
				}
				slices.Sort(wantQuery)
				if got := slices.Sorted(maps.Keys(query)); !slices.Equal(got, wantQuery) {
					t.Errorf("query = %v, want %v", got, wantQuery)
				}
				if got, want := sent.header.Get("Idempotency-Key") != "", e.takes("Idempotency-Key"); got != want {
					t.Errorf("sent an idempotency key: %t, want %t", got, want)
				}
				checkBody(t, contract, e, sent.body, true)
			})
		})
	}
}

func checkBody(t *testing.T, contract contract, e endpoint, sent string, full bool) {
	t.Helper()
	request, ok := e.specification["requestBody"].(object)
	if !ok {
		if sent != "" {
			t.Errorf("sent the body %s, but the API reads none", sent)
		}
		return
	}
	schema := request["content"].(object)["application/json"].(object)["schema"].(object)
	var body any
	if err := json.Unmarshal([]byte(sent), &body); err != nil {
		t.Fatalf("the body %q isn't JSON: %v", sent, err)
	}
	for _, problem := range contract.problems(schema, body, "body") {
		t.Error(problem)
	}
	if full {
		for _, name := range contract.missing(schema, body, "body") {
			t.Errorf("%s wasn't sent", name)
		}
	}
}

// Without parameters, a request must not have an optional value, or null where the API
// wants a list.
func TestEveryMethodWorksWithoutParameters(t *testing.T) {
	contract := readContract(t)
	for _, e := range contract.endpoints {
		t.Run(e.name(), func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				reply, _ := contract.answerWith(e, false)
				tenant := newTenant(t, reply)

				if _, err := callMethod(t, tenant.client(t), e, "none"); err != nil && err.Error() != subimage.ErrSecretLost.Error() {
					t.Fatal(err)
				}

				sent := tenant.received()[0]
				query, _ := url.ParseQuery(sent.query)
				for _, parameter := range e.parameters("query") {
					if name := parameter["name"].(string); query.Has(name) != (parameter["required"] == true) {
						t.Errorf("sent %s in the query: %t", name, query.Has(name))
					}
				}
				request, ok := e.specification["requestBody"].(object)
				if !ok {
					return
				}
				schema := contract.resolve(request["content"].(object)["application/json"].(object)["schema"].(object))
				var body object
				if err := json.Unmarshal([]byte(sent.body), &body); err != nil {
					t.Fatal(err)
				}
				for name := range body {
					if !isRequired(schema, name) {
						t.Errorf("sent the optional value %s", name)
					}
				}
				for name, property := range schema["properties"].(object) {
					value, sent := body[name]
					if !sent && isRequired(schema, name) {
						t.Errorf("%s wasn't sent", name)
					}
					if sent && value == nil && !contract.canBeNull(property.(object)) {
						t.Errorf("sent null for %s", name)
					}
				}
			})
		})
	}
}

// secrets are the fields of responses that print as redacted.
var secrets = []string{"client_secret", "password", "oauth_key"}

// expected is what a caller can see of a response: everything but the deprecated fields
// and what the caller asked for.
func expected(content any, isPage bool) any {
	switch content := content.(type) {
	case object:
		result := object{}
		for name, value := range content {
			if isPage && (name == "limit" || name == "offset") {
				continue
			}
			result[name] = expected(value, false)
			if slices.Contains(secrets, name) && value != nil {
				result[name] = "[redacted]"
			} else if slices.Contains(secrets, name) {
				result[name] = ""
			}
		}
		return result
	case []any:
		result := make([]any, len(content))
		for i, item := range content {
			result[i] = expected(item, false)
		}
		return result
	}
	return content
}

// differences says what got doesn't have of want. A field that the API left out has its
// zero value, and the total of a list that the API doesn't count can be anything.
func differences(got, want any, path string) []string {
	var found []string
	switch want := want.(type) {
	case object:
		got, _ := got.(object)
		for name := range want {
			found = append(found, differences(got[name], want[name], path+"."+name)...)
		}
		for name, value := range got {
			_, sent := want[name]
			isZero := value == nil || value == false || value == "" || value == 0.0
			if !sent && !isZero && name != "total_count" {
				found = append(found, fmt.Sprintf("%s.%s is %v, and the API didn't send it", path, name, value))
			}
		}
		return found
	case []any:
		got, _ := got.([]any)
		if len(got) != len(want) {
			return []string{fmt.Sprintf("%s has %d items, and the API sent %d", path, len(got), len(want))}
		}
		for i := range want {
			found = append(found, differences(got[i], want[i], path+"[]")...)
		}
		return found
	}
	if got != want {
		return []string{fmt.Sprintf("%s is %v, and the API sent %v", path, got, want)}
	}
	return nil
}

func TestEveryMethodReturnsWhatTheAPISends(t *testing.T) {
	contract := readContract(t)
	for _, e := range contract.endpoints {
		t.Run(e.name(), func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				reply, body := contract.answerWith(e, true)
				tenant := newTenant(t, reply)

				result, err := callMethod(t, tenant.client(t), e, "none")

				if err != nil {
					t.Fatal(err)
				}
				if result == nil {
					var content object
					if err := json.Unmarshal([]byte(body), &content); err != nil {
						t.Fatal(err)
					}
					for name := range content {
						if name != "success" && name != "message" && name != "error" {
							t.Errorf("the method doesn't return %s", name)
						}
					}
					return
				}
				if text, ok := result.(string); ok {
					if text != body {
						t.Errorf("result = %q, want %q", text, body)
					}
					return
				}
				written, err := json.Marshal(result)
				if err != nil {
					t.Fatal(err)
				}
				var got, sent any
				if err := json.Unmarshal(written, &got); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal([]byte(body), &sent); err != nil {
					t.Fatal(err)
				}
				want := expected(sent, strings.HasPrefix(e.method, "List"))
				for _, difference := range differences(got, want, "result") {
					t.Error(difference)
				}
			})
		})
	}
}

func TestEveryMethodReadsNull(t *testing.T) {
	contract := readContract(t)
	for _, e := range contract.endpoints {
		t.Run(e.name(), func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				reply, body := contract.answerWith(e, false)
				tenant := newTenant(t, reply)

				result, err := callMethod(t, tenant.client(t), e, "none")

				if err != nil && err.Error() != subimage.ErrSecretLost.Error() {
					t.Fatal(err)
				}
				written, _ := json.Marshal(result)
				var got, sent object
				if json.Unmarshal(written, &got) != nil || json.Unmarshal([]byte(body), &sent) != nil {
					return // A log.
				}
				for name, value := range sent {
					if value == nil && got[name] != nil && !slices.Contains(secrets, name) {
						t.Errorf("%s is %v, and the API sent null", name, got[name])
					}
				}
			})
		})
	}
}

func TestEveryMethodKnowsWhetherItHasScopes(t *testing.T) {
	contract := readContract(t)
	for _, e := range contract.endpoints {
		t.Run(e.name(), func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				reply, _ := contract.answerWith(e, true)
				tenant := newTenant(t, reply)

				_, err := callMethod(t, tenant.client(t), e, "none", subimage.WithScope("production"))

				if !e.takes("X-Scope-Id") {
					if err == nil || len(tenant.received()) > 0 {
						t.Errorf("err = %v after %d requests, want an error before the first one", err, len(tenant.received()))
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if got := tenant.received()[0].header.Get("X-Scope-Id"); got != "production" {
					t.Errorf("X-Scope-Id = %q, want the scope", got)
				}
			})
		})
	}
}
