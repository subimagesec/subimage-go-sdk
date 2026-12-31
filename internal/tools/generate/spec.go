package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// specification is the part of an OpenAPI document that the SDK needs.
type specification struct {
	Paths      map[string]map[string]*operation `json:"paths"`
	Components struct {
		Schemas map[string]*schema `json:"schemas"`
	} `json:"components"`
}

type operation struct {
	ID          string       `json:"operationId"`
	Description string       `json:"description"`
	Deprecated  bool         `json:"deprecated"`
	Parameters  []*parameter `json:"parameters"`
	RequestBody *struct {
		Required bool             `json:"required"`
		Content  map[string]media `json:"content"`
	} `json:"requestBody"`
	Responses map[string]struct {
		Content map[string]media `json:"content"`
	} `json:"responses"`

	method, path string
}

type media struct {
	Schema *schema `json:"schema"`
}

type parameter struct {
	Name        string  `json:"name"`
	In          string  `json:"in"`
	Description string  `json:"description"`
	Required    bool    `json:"required"`
	Schema      *schema `json:"schema"`
}

// schema has every keyword that the generator knows. Another one is an error, because it
// can change what a value looks like.
type schema struct {
	Ref                  string             `json:"$ref"`
	Type                 string             `json:"type"`
	Format               string             `json:"format"`
	Description          string             `json:"description"`
	Properties           map[string]*schema `json:"properties"`
	Required             []string           `json:"required"`
	Items                *schema            `json:"items"`
	AdditionalProperties json.RawMessage    `json:"additionalProperties"`
	AnyOf                []*schema          `json:"anyOf"`
	OneOf                []*schema          `json:"oneOf"`
	Enum                 []string           `json:"enum"`
	Const                any                `json:"const"`
	Default              any                `json:"default"`
	Maximum              *int               `json:"maximum"`
	Deprecated           bool               `json:"deprecated"`
	Discriminator        *struct {
		PropertyName string            `json:"propertyName"`
		Mapping      map[string]string `json:"mapping"`
	} `json:"discriminator"`

	// The API checks these itself, and its errors name the field.
	Minimum          any `json:"minimum"`
	ExclusiveMinimum any `json:"exclusiveMinimum"`
	MinLength        any `json:"minLength"`
	MaxLength        any `json:"maxLength"`
	MinItems         any `json:"minItems"`
	MaxItems         any `json:"maxItems"`
	MinProperties    any `json:"minProperties"`
	MaxProperties    any `json:"maxProperties"`
	Pattern          any `json:"pattern"`
	// These don't change what a value looks like.
	Title     any `json:"title"`
	Examples  any `json:"examples"`
	ReadOnly  any `json:"readOnly"`
	WriteOnly any `json:"writeOnly"`
	Sunset    any `json:"x-sunset"`
}

// UnmarshalJSON refuses a keyword that the generator doesn't know, at any depth.
func (s *schema) UnmarshalJSON(raw []byte) error {
	type plain schema
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode((*plain)(s)); err != nil {
		return err
	}
	if bytes.HasPrefix(s.AdditionalProperties, []byte("{")) {
		return json.Unmarshal(s.AdditionalProperties, new(schema))
	}
	return nil
}

func parseSpec(raw []byte) (*specification, error) {
	// This is only for the name in the error.
	var named struct {
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &named); err != nil {
		return nil, err
	}
	for _, name := range sortedKeys(named.Components.Schemas) {
		if err := json.Unmarshal(named.Components.Schemas[name], new(schema)); err != nil {
			return nil, fmt.Errorf("the generator can't read the schema %s: %w", name, err)
		}
	}
	var spec specification
	if err := json.Unmarshal(raw, &spec); err != nil {
		return nil, fmt.Errorf("the generator can't read a parameter, a request, or a response: %w", err)
	}
	return &spec, nil
}

// operations returns the current operations by their IDs.
func (s *specification) operations() map[string]*operation {
	found := map[string]*operation{}
	for path, methods := range s.Paths {
		for method, operation := range methods {
			if operation.Deprecated {
				continue
			}
			operation.method, operation.path = strings.ToUpper(method), path
			found[operation.ID] = operation
		}
	}
	return found
}

// refName returns the name of the schema that the reference leads to, if there is one.
func (s *schema) refName() string { return strings.TrimPrefix(s.Ref, "#/components/schemas/") }

// split takes null out of the types that a value can have.
func (s *schema) split() (variants []*schema, nullable bool) {
	if len(s.AnyOf)+len(s.OneOf) == 0 {
		return []*schema{s}, false
	}
	for _, variant := range slices.Concat(s.AnyOf, s.OneOf) {
		if variant.Type == "null" {
			nullable = true
			continue
		}
		variants = append(variants, variant)
	}
	return variants, nullable
}

// fields returns the names of the properties: the ID, the required ones, and the rest. It
// leaves out the deprecated ones.
func (s *schema) fields(isID func(string) bool) []string {
	var names []string
	for _, name := range sortedKeys(s.Properties) {
		if !s.Properties[name].Deprecated {
			names = append(names, name)
		}
	}
	rank := func(name string) int {
		if isID(name) {
			return -1
		}
		if at := slices.Index(s.Required, name); at >= 0 {
			return at
		}
		return len(s.Required)
	}
	slices.SortStableFunc(names, func(a, b string) int { return rank(a) - rank(b) })
	return names
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }
