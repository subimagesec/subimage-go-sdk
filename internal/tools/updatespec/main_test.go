package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSpecificationHasNoDeprecatedOperations(t *testing.T) {
	got := update(t, `{
		"info": {"title": "The whole API", "version": "7"},
		"tags": [{"name": "credentials"}],
		"paths": {
			"/api/credentials": {
				"get": {"schema": {"$ref": "#/components/schemas/Page"}},
				"put": {"deprecated": true, "schema": {"$ref": "#/components/schemas/Old"}}
			},
			"/api/configurations/old": {"get": {"deprecated": true}}
		},
		"components": {"schemas": {
			"Page": {"discriminator": {"mapping": {"a": "#/components/schemas/Item"}}},
			"Item": {"self": {"$ref": "#/components/schemas/Item"}},
			"Old": {}, "Unused": {}
		}}
	}`)

	want := `{
  "components": {
    "schemas": {
      "Item": {
        "self": {
          "$ref": "#/components/schemas/Item"
        }
      },
      "Page": {
        "discriminator": {
          "mapping": {
            "a": "#/components/schemas/Item"
          }
        }
      }
    }
  },
  "info": {
    "title": "Subimage REST API",
    "version": "latest"
  },
  "paths": {
    "/api/credentials": {
      "get": {
        "schema": {
          "$ref": "#/components/schemas/Page"
        }
      }
    }
  }
}
`
	if got != want {
		t.Errorf("the specification is:\n%s\nwant:\n%s", got, want)
	}
}

// Such a specification would generate a client without any calls.
func TestSpecificationWithoutOperationsIsRefused(t *testing.T) {
	from, to := filepath.Join(t.TempDir(), "from.json"), filepath.Join(t.TempDir(), "to.json")
	for path, content := range map[string]string{from: `{"paths": {"/api/issues": {"get": {"deprecated": true}}}}`, to: "old"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := run(from, to); err == nil {
		t.Error("the specification was accepted")
	}
	if kept, err := os.ReadFile(to); err != nil || string(kept) != "old" {
		t.Errorf("the old specification is now %q, with the error %v", kept, err)
	}
}

// update runs the command on a specification, and returns the file that it writes.
func update(t *testing.T, spec string) string {
	t.Helper()
	from, to := filepath.Join(t.TempDir(), "from.json"), filepath.Join(t.TempDir(), "to.json")
	if err := os.WriteFile(from, []byte(spec), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(from, to); err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(to)
	if err != nil {
		t.Fatal(err)
	}
	return string(written)
}
