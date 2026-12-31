package main

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// names is what names.txt decides.
type names struct {
	methods  []*method
	types    map[string]string // By schema.
	enums    []*enum
	unions   map[string]string // By place.
	fields   map[string]field  // By place.
	nullable map[string]bool   // By place.
	notes    map[string]string // By operation.
	words    map[string]string

	// unused has each line that the specification didn't need yet.
	unused map[string]bool
}

// A place is SCHEMA.FIELD or OPERATION.PARAMETER.

type method struct {
	service, name string
	operationID   string
	params        string
	item          string
	reads         bool
	showsOnce     string
}

type enum struct {
	name   string
	places []string
	// values are the ones that the specification mentions only in its text.
	values []string
}

type field struct {
	name, goType string
	embed        bool
}

func parseNames(text string) (*names, error) {
	n := &names{
		types: map[string]string{}, unions: map[string]string{}, fields: map[string]field{},
		nullable: map[string]bool{}, notes: map[string]string{}, words: map[string]string{}, unused: map[string]bool{},
	}
	var errs []error
	section := ""
	for i, line := range strings.Split(text, "\n") {
		words := strings.Fields(line)
		if len(words) == 0 || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			section = strings.TrimSpace(line)
			continue
		}
		if err := n.add(section, words); err != nil {
			errs = append(errs, fmt.Errorf("line %d: %w", i+1, err))
		}
	}
	return n, errors.Join(errs...)
}

func (n *names) add(section string, words []string) error {
	if len(words) < 2 {
		return errors.New("a line has at least two words")
	}
	first, second, rest := words[0], words[1], words[2:]
	switch section {
	case "[operations]":
		return n.addMethod(first, second, rest)
	case "[enums]":
		added := &enum{name: first}
		for _, word := range words[1:] {
			if value, ok := strings.CutPrefix(word, "+"); ok {
				added.values = append(added.values, value)
				continue
			}
			added.places = append(added.places, word)
			if err := n.expect("enum", word); err != nil {
				return err
			}
		}
		n.enums = append(n.enums, added)
		return nil
	case "[notes]":
		n.notes[first] = strings.Join(words[1:], " ")
		return n.expect("note", first)
	case "[unions]":
		for _, place := range words[1:] {
			n.unions[place] = first
			if err := n.expect("union", place); err != nil {
				return err
			}
		}
		return nil
	case "[fields]":
		named := field{name: second}
		for _, option := range rest {
			key, value, _ := strings.Cut(option, "=")
			switch key {
			case "type":
				if value == "" {
					return errors.New("the option type needs a value")
				}
				named.goType = value
			case "embed":
				named.embed = true
			default:
				return fmt.Errorf("unknown option %q", option)
			}
		}
		n.fields[first] = named
		return n.expect("field", first)
	}
	if len(rest) > 0 {
		return errors.New("a line here has two words")
	}
	switch section {
	case "[types]":
		n.types[first] = second
		return n.expect("type", first)
	case "[nullable]":
		if second != "yes" && second != "no" {
			return errors.New("the answer is yes or no")
		}
		n.nullable[first] = second == "yes"
		return n.expect("nullable", first)
	case "[words]":
		n.words[first] = second
		return nil
	}
	return fmt.Errorf("unknown section %q", section)
}

func (n *names) addMethod(name, operationID string, options []string) error {
	service, short, ok := strings.Cut(name, ".")
	if !ok {
		return errors.New("a method has the form SERVICE.METHOD")
	}
	added := &method{service: service, name: short, operationID: operationID}
	for _, option := range options {
		key, value, _ := strings.Cut(option, "=")
		switch key {
		case "params":
			added.params = value
		case "item":
			added.item = value
		case "reads":
			added.reads = true
		case "shows-once":
			added.showsOnce = value
		default:
			return fmt.Errorf("unknown option %q", option)
		}
	}
	n.methods = append(n.methods, added)
	return n.expect("operation", operationID)
}

// expect notes a line that the specification must need.
func (n *names) expect(kind, key string) error {
	key = kind + " " + key
	if n.unused[key] {
		return fmt.Errorf("the %s is there twice", key)
	}
	n.unused[key] = true
	return nil
}

func (n *names) use(kind, key string) { delete(n.unused, kind+" "+key) }

var separator = regexp.MustCompile(`[^A-Za-z0-9]+`)

// exported turns a name such as cve_id into CVEID.
func (n *names) exported(name string) string {
	var result strings.Builder
	for _, word := range separator.Split(name, -1) {
		if known, ok := n.words[strings.ToLower(word)]; ok {
			result.WriteString(known)
			continue
		}
		if word == "" {
			continue
		}
		if word == strings.ToUpper(word) {
			word = strings.ToLower(word)
		}
		result.WriteString(strings.ToUpper(word[:1]) + word[1:])
	}
	return result.String()
}

// unexported turns a name such as cve_id into cveID.
func (n *names) unexported(name string) string {
	first, rest, _ := strings.Cut(name, "_")
	return strings.ToLower(first) + n.exported(rest)
}

// field returns the name and the options of the field at a place.
func (n *names) field(place, name string) field {
	named, ok := n.fields[place]
	if !ok {
		return field{name: n.exported(name)}
	}
	n.use("field", place)
	return named
}

func (n *names) enumAt(place string) *enum {
	at := slices.IndexFunc(n.enums, func(e *enum) bool { return slices.Contains(e.places, place) })
	if at < 0 {
		return nil
	}
	n.use("enum", place)
	return n.enums[at]
}

func isExported(name string) bool { return name != "" && unicode.IsUpper(rune(name[0])) }
