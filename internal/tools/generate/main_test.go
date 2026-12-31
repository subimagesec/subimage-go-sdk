package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const smallSpec = `{
	"paths": {
		"/api/things": {
			"get": {
				"operationId": "list_things",
				"parameters": [{"name": "limit", "in": "query", "schema": {"type": "integer", "maximum": 50, "default": 10}}],
				"responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/ThingsResponse"}}}}}
			}
		},
		"/api/things/{thing_id}": {
			"patch": {
				"operationId": "update_thing",
				"parameters": [{"name": "thing_id", "in": "path", "required": true, "schema": {"type": "string"}}],
				"requestBody": {"required": true, "content": {"application/json": {"schema": {"$ref": "#/components/schemas/ThingPatch"}}}},
				"responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/ThingResponse"}}}}}
			}
		}
	},
	"components": {"schemas": {
		"ThingsResponse": {"type": "object", "properties": {
			"items": {"type": "array", "items": {"$ref": "#/components/schemas/ThingResponse"}},
			"total_count": {"type": "integer"}
		}},
		"ThingResponse": {"type": "object", "properties": {
			"thing_id": {"type": "string"},
			"color": {"type": "string", "enum": ["red", "blue"]}
		}},
		"ThingPatch": {"type": "object", "properties": {
			"note": {"anyOf": [{"type": "string"}, {"type": "null"}]}
		}}
	}}
}`

const smallNames = `
[operations]
Things.List list_things params=ThingListParams
Things.Update update_thing
[types]
ThingsResponse Page
ThingResponse Thing
ThingPatch ThingUpdateParams
[enums]
Color ThingResponse.color
[nullable]
ThingPatch.note yes
[words]
id ID
`

// The files in the repository must be what "make generate" writes.
func TestGeneratedFilesAreCurrent(t *testing.T) {
	const root = "../../.."
	directory := t.TempDir()

	if err := run(filepath.Join(root, "api/openapi.json"), filepath.Join(root, "api/names.txt"), directory); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"services.gen.go", "types.gen.go"} {
		if read(t, filepath.Join(directory, name)) != read(t, filepath.Join(root, name)) {
			t.Errorf(`%s is out of date. Run "make generate"`, name)
		}
	}
}

func TestSmallSpecificationIsEnough(t *testing.T) {
	if message, _ := generateFrom(t, smallSpec, smallNames); message != "" {
		t.Fatal(message)
	}
}

// Each change of the API must not reach the public API of the SDK before somebody decides
// how.
func TestGeneratorStopsAtWhatNobodyDecided(t *testing.T) {
	for name, test := range map[string]struct {
		// The first text is replaced by the second one, in the specification or the names.
		old, new string
		want     string
	}{
		"operation without a name":     {"Things.Update update_thing\n", "", "[operations] has no name for update_thing: PATCH /api/things/{thing_id}"},
		"schema without a name":        {"ThingResponse Thing\n", "", "[types] has no name for the schema ThingResponse"},
		"values without a name":        {"Color ThingResponse.color\n", "", "[enums] has no name for the values of ThingResponse.color: red, blue"},
		"null that nobody checked":     {"ThingPatch.note yes\n", "", "[nullable] doesn't say whether null in ThingPatch.note means something else"},
		"filters without a type":       {" params=ThingListParams", "", "[operations] has no params for list_things"},
		"operation that went away":     {`"operationId": "update_thing"`, `"operationId": "update_thing", "deprecated": true`, "[operations] has update_thing, which the specification doesn't have"},
		"name that nothing uses":       {"id ID\n", "id ID\n[fields]\nThingResponse.size Size\n", "names.txt has the field ThingResponse.size, which the specification doesn't need"},
		"same name for two fields":     {"id ID\n", "id ID\n[fields]\nThingResponse.color ThingID\n", "have the same name"},
		"same type for other fields":   {"ThingPatch ThingUpdateParams", "ThingPatch Thing", "[types] uses Thing for schemas with different fields"},
		"page with more than its list": {`"total_count": {"type": "integer"}`, `"total_count": {"type": "integer"}, "red_count": {"type": "integer"}`, `[types] says Page for the list ThingsResponse, which has these other fields: ["red_count"]`},
		"unknown keyword":              {`"color": {"type": "string"`, `"color": {"not": {}, "type": "string"`, `can't read the schema ThingResponse: json: unknown field "not"`},
		"unknown format":               {`"thing_id": {"type": "string"}`, `"thing_id": {"type": "string", "format": "binary"}`, "doesn't support the type of ThingResponse.thing_id"},
		"shapes without a name":        {`"thing_id": {"type": "string"}`, `"thing_id": {"anyOf": [{"$ref": "#/components/schemas/ThingPatch"}, {"$ref": "#/components/schemas/ThingsResponse"}]}`, "[unions] has no name for the shapes of ThingResponse.thing_id"},
		"answer that isn't used":       {"ThingResponse Thing\n", "ThingResponse -\n", "[types] has no type for ThingResponse, but it has the field color"},
		"type that no longer fits":     {"id ID\n", "id ID\n[fields]\nThingResponse.thing_id ID type=int64\n", "[fields] says type=int64 for ThingResponse.thing_id, which doesn't fit the specification"},
		"errors that are a text":       {`"responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/ThingsResponse"}}}}`, `"responses": {"4XX": {"content": {"text/plain": {"schema": {"type": "string"}}}}, "200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/ThingsResponse"}}}}`, "doesn't support the response 4XX of list_things"},
		"filter that isn't text":       {`[{"name": "limit"`, `[{"name": "score", "in": "query", "schema": {"type": "number"}}, {"name": "limit"`, "doesn't support list_things.score, a query parameter of the type float64"},
		"filter that is an object":     {`[{"name": "limit"`, `[{"name": "labels", "in": "query", "schema": {"type": "object", "additionalProperties": {"type": "string"}}}, {"name": "limit"`, "doesn't support list_things.labels, a query parameter of the type map[string]string"},
		"unknown keyword in a map":     {`"thing_id": {"type": "string"}`, `"thing_id": {"type": "object", "additionalProperties": {"not": {}}}`, `unknown field "not"`},
		"unknown keyword in a filter":  {`"maximum": 50`, `"not": {}, "maximum": 50`, `can't read a parameter, a request, or a response: json: unknown field "not"`},
		"message that can be missing":  {"ThingResponse Thing\n", "ThingResponse -\n", "[types] has no type for ThingResponse, but it doesn't always have a message"},
		"note that nothing uses":       {"id ID\n", "id ID\n[notes]\nget_thing Read it.\n", "names.txt has the note get_thing"},
		"secret that isn't marked":     {`"thing_id": {"type": "string"}`, `"thing_id": {"type": "string"}, "signing_secret": {"type": "string"}`, "ThingResponse.signing_secret looks like a secret"},
		"list named like an item":      {"Things.List ", "Things.Get ", "[types] says Page for the schema ThingsResponse, which needs a type"},
		"item named like a list":       {"Things.Update ", "Things.ListOne ", "only a list has a name that starts with List"},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(smallSpec+smallNames, test.old) {
				t.Fatalf("nothing has the text %s", test.old)
			}

			message, written := generateFrom(t, strings.Replace(smallSpec, test.old, test.new, 1), strings.Replace(smallNames, test.old, test.new, 1))

			if !strings.Contains(message, test.want) {
				t.Errorf("the generator says:\n%s\nwant:\n%s", message, test.want)
			}
			if written {
				t.Error("the generator wrote files")
			}
		})
	}
}

// A filter is a pointer if its zero value isn't what the API uses without it.
func TestTypeOfAFilter(t *testing.T) {
	for schema, want := range map[string]string{
		`{"type": "integer"}`:                               "*int",
		`{"type": "integer", "minimum": 0}`:                 "*int",
		`{"type": "integer", "minimum": -1, "default": -1}`: "*int",
		`{"type": "integer", "minimum": 0, "default": 0}`:   "int",
		`{"type": "integer", "minimum": 1}`:                 "int",
		`{"type": "boolean"}`:                               "*bool",
		`{"type": "string"}`:                                "string",
		`{"type": "array", "items": {"type": "boolean"}}`:   "[]bool",
		`{"type": "array", "items": {"type": "integer"}}`:   "[]int",
	} {
		directory := t.TempDir()
		specFile, namesFile := filepath.Join(directory, "spec.json"), filepath.Join(directory, "names.txt")
		spec := strings.Replace(smallSpec, `[{"name": "limit"`, `[{"name": "size", "in": "query", "schema": `+schema+`}, {"name": "limit"`, 1)
		for path, content := range map[string]string{specFile: spec, namesFile: smallNames} {
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		if err := run(specFile, namesFile, directory); err != nil {
			t.Fatal(err)
		}

		if code := strings.Join(strings.Fields(read(t, filepath.Join(directory, "services.gen.go"))), " "); !strings.Contains(code, "Size "+want+" `query") {
			t.Errorf("%s isn't a field of the type %s", schema, want)
		}
	}
}

func TestRenamedArgumentKeepsItsPlaceInThePath(t *testing.T) {
	directory := t.TempDir()
	specFile, namesFile := filepath.Join(directory, "spec.json"), filepath.Join(directory, "names.txt")
	spec := strings.NewReplacer(
		`"/api/things/{thing_id}"`, `"/api/things/{thing_id}/parts/{part_id}"`,
		`[{"name": "thing_id"`, `[{"name": "part_id", "in": "path", "required": true, "schema": {"type": "string"}}, {"name": "thing_id"`,
	).Replace(smallSpec)
	for path, content := range map[string]string{specFile: spec, namesFile: smallNames + "[fields]\nupdate_thing.part_id piece\n"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := run(specFile, namesFile, directory); err != nil {
		t.Fatal(err)
	}

	if code := read(t, filepath.Join(directory, "services.gen.go")); !strings.Contains(code, "thingID, piece string") {
		t.Error("the arguments don't have the order of the path")
	}
}

func TestGeneratorReportsAllProblemsAtOnce(t *testing.T) {
	names := strings.Replace(smallNames, "Color ThingResponse.color\n", "", 1)
	names = strings.Replace(names, "ThingPatch.note yes\n", "", 1)

	message, _ := generateFrom(t, smallSpec, names)

	if !strings.Contains(message, "[enums]") || !strings.Contains(message, "[nullable]") {
		t.Errorf("the generator says:\n%s\nwant both problems", message)
	}
}

func TestNamesThatCannotBeRead(t *testing.T) {
	for line, want := range map[string]string{
		"[types]\nThing":            "line 2: a line has at least two words",
		"[types]\nA B\nA C":         "line 3: the type A is there twice",
		"[fields]\nA.b C type":      "line 2: the option type needs a value",
		"[nullable]\nA.b maybe":     "line 2: the answer is yes or no",
		"[operations]\nA.B c d":     `line 2: unknown option "d"`,
		"[operations]\nThings list": "line 2: a method has the form SERVICE.METHOD",
		"[typos]\nA B":              `line 2: unknown section "[typos]"`,
	} {
		if message, _ := generateFrom(t, smallSpec, line); !strings.Contains(message, want) {
			t.Errorf("%q gives %q, want %q", line, message, want)
		}
	}
}

// generateFrom returns the error of the command, and whether it wrote anything.
func generateFrom(t *testing.T, spec, names string) (message string, written bool) {
	t.Helper()
	directory, to := t.TempDir(), t.TempDir()
	specFile, namesFile := filepath.Join(directory, "spec.json"), filepath.Join(directory, "names.txt")
	for path, content := range map[string]string{specFile: spec, namesFile: names} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := run(specFile, namesFile, to); err != nil {
		message = err.Error()
	}
	files, err := os.ReadDir(to)
	if err != nil {
		t.Fatal(err)
	}
	return message, len(files) > 0
}

func read(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}
