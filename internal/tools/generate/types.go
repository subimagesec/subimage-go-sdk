package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// generator collects what it can't decide in errs, so that one run reports all of it.
type generator struct {
	spec  *specification
	names *names
	errs  []error

	// sent and received have the Go types that requests and responses need.
	sent, received map[string]bool
	// replaced has the Go types that a PUT or a PATCH sends.
	replaced map[string]bool

	enums  map[string][]string
	unions map[string]*union
	// variants has the discriminator of each schema that is a variant of a union.
	variants map[string]tag
	// pages has the type of the items of each schema that is a page with more than items.
	pages map[string]string
}

type tag struct{ field, value string }

type union struct {
	name string
	// key is the property that names the variant. It's empty if nothing does.
	key      string
	variants []variant
}

type variant struct {
	goType string
	// value is the value of the key, or the property that only this variant has.
	value string
}

func (g *generator) fail(format string, values ...any) {
	g.errs = append(g.errs, fmt.Errorf(format, values...))
}

// typeName returns the Go type of a schema.
func (g *generator) typeName(schemaName string) string {
	g.names.use("type", schemaName)
	name, ok := g.names.types[schemaName]
	if !ok {
		g.fail("[types] has no name for the schema %s", schemaName)
	}
	return name
}

func (g *generator) schema(name string) *schema {
	found, ok := g.spec.Components.Schemas[name]
	if !ok {
		g.fail("the specification has no schema %s", name)
		return &schema{}
	}
	return found
}

// handWritten has the types that [fields] can give to a value, with what the specification
// must say about it.
var handWritten = map[string][][]string{
	"int64":            {{"integer"}},
	"string":           {{"string"}},
	"Secret":           {{"string"}},
	"CredentialSecret": {{"map of string", "string"}},
}

func kindsOf(variants []*schema) []string {
	var kinds []string
	for _, variant := range variants {
		kind := variant.Type
		var item schema
		if kind == "object" && json.Unmarshal(variant.AdditionalProperties, &item) == nil {
			kind = "map of " + item.Type
		}
		kinds = append(kinds, kind)
	}
	slices.Sort(kinds)
	return kinds
}

// secretName matches the field of a string that must not end up in a log.
var secretName = regexp.MustCompile(`\.\w*(secret|password|passphrase|token|private_key|api_key|oauth_key)$`)

// goType returns the type of a value without null, and whether it can be null.
func (g *generator) goType(place string, s *schema) (goType string, nullable bool) {
	variants, nullable := s.split()
	if named, ok := g.names.fields[place]; ok && named.goType != "" {
		if !slices.ContainsFunc(handWritten[named.goType], func(kinds []string) bool { return slices.Equal(kinds, kindsOf(variants)) }) {
			g.fail("[fields] says type=%s for %s, which doesn't fit the specification", named.goType, place)
		}
		return named.goType, nullable
	}
	if e := g.names.enumAt(place); e != nil {
		return g.enumType(place, e, variants), nullable
	}
	if len(variants) != 1 {
		return g.unionType(place, s, variants), nullable
	}
	value := variants[0]
	if len(value.AnyOf)+len(value.OneOf) > 0 {
		goType, inner := g.goType(place, value)
		return goType, nullable || inner
	}
	switch {
	case value.Ref != "":
		return g.refType(value.refName()), nullable
	case value.Enum != nil:
		g.fail("[enums] has no name for the values of %s: %s", place, strings.Join(value.Enum, ", "))
	case value.Type == "string":
		switch value.Format {
		case "date-time":
			return "time.Time", nullable
		case "password":
			return "Secret", nullable
		case "", "date":
			if secretName.MatchString(place) {
				g.fail("%s looks like a secret: [fields] must say type=Secret, or type=string if it isn't one", place)
			}
			return "string", nullable
		}
	case value.Type == "integer":
		return "int", nullable
	case value.Type == "number":
		return "float64", nullable
	case value.Type == "boolean":
		return "bool", nullable
	case value.Type == "array":
		item, canBeNull := g.goType(place, value.Items)
		if !canBeNull {
			return "[]" + item, nullable
		}
	case value.Type == "object" && value.Properties == nil:
		if item, ok := g.mapItem(place, value); ok {
			return "map[string]" + item, nullable
		}
	case value.Type == "" && value.Const == nil:
		return "any", nullable
	}
	g.fail("the generator doesn't support the type of %s", place)
	return "any", nullable
}

func (g *generator) mapItem(place string, s *schema) (string, bool) {
	if len(s.AdditionalProperties) == 0 || string(s.AdditionalProperties) == "true" {
		return "any", true
	}
	var item schema
	if json.Unmarshal(s.AdditionalProperties, &item) != nil {
		return "", false
	}
	goType, nullable := g.goType(place, &item)
	return goType, !nullable
}

func (g *generator) refType(name string) string {
	goType := g.typeName(name)
	if goType == "Page" || goType == "-" {
		g.fail("[types] says %s for the schema %s, which needs a type", goType, name)
	}
	if target := g.schema(name); target.Enum != nil {
		g.addValues(goType, target.Enum)
	}
	return goType
}

func (g *generator) enumType(place string, e *enum, variants []*schema) string {
	prefix := ""
	for _, value := range variants {
		if value.Type == "array" {
			prefix, value = "[]", value.Items
		}
		if value.Type != "string" {
			g.fail("[enums] has %s, which isn't a string", place)
		}
		g.addValues(e.name, value.Enum)
		if constant, ok := value.Const.(string); ok {
			g.addValues(e.name, []string{constant})
		}
	}
	return prefix + e.name
}

func (g *generator) addValues(goType string, values []string) {
	for _, value := range values {
		if !slices.Contains(g.enums[goType], value) {
			g.enums[goType] = append(g.enums[goType], value)
		}
	}
}

func (g *generator) unionType(place string, s *schema, variants []*schema) string {
	name, ok := g.names.unions[place]
	if !ok {
		g.fail("[unions] has no name for the shapes of %s", place)
		return "any"
	}
	g.names.use("union", place)
	found := &union{name: name}
	key, values := g.discriminator(s, variants)
	found.key = key
	for _, value := range variants {
		if value.Ref == "" {
			g.fail("the generator doesn't support a shape of %s that isn't a schema of its own", place)
			return "any"
		}
		schemaName := value.refName()
		member := variant{goType: g.typeName(schemaName)}
		if key == "" {
			member.value = g.ownProperty(schemaName, variants)
		} else {
			member.value = values[schemaName]
			g.variants[schemaName] = tag{field: key, value: member.value}
		}
		if member.value == "" {
			g.fail("nothing tells the shape %s of %s from the others", schemaName, place)
		}
		found.variants = append(found.variants, member)
	}
	slices.SortFunc(found.variants, func(a, b variant) int { return strings.Compare(a.goType, b.goType) })
	if known := g.unions[name]; known != nil && (known.key != found.key || !slices.Equal(known.variants, found.variants)) {
		// A place can allow fewer shapes than another. Only the widest one counts.
		merged := slices.Concat(known.variants, found.variants)
		slices.SortFunc(merged, func(a, b variant) int { return strings.Compare(a.goType, b.goType) })
		found.variants = slices.Compact(merged)
		if known.key != found.key || key == "" {
			g.fail("[unions] uses %s for shapes that don't fit together, such as those of %s", name, place)
		}
	}
	g.unions[name] = found
	return name
}

// discriminator returns the property that names the shape of a value, and its value for
// each schema. The specification doesn't always say that a property has this job.
func (g *generator) discriminator(s *schema, variants []*schema) (string, map[string]string) {
	values := map[string]string{}
	if s.Discriminator != nil {
		for value, ref := range s.Discriminator.Mapping {
			values[strings.TrimPrefix(ref, "#/components/schemas/")] = value
		}
		return s.Discriminator.PropertyName, values
	}
	for _, property := range g.schema(variants[0].refName()).Required {
		clear(values)
		for _, variant := range variants {
			if p := g.schema(variant.refName()).Properties[property]; p != nil {
				values[variant.refName()], _ = p.Const.(string)
			}
		}
		if len(values) == len(variants) && !slices.Contains(slices.Collect(maps.Values(values)), "") {
			return property, values
		}
	}
	return "", nil
}

// ownProperty returns a property that a shape always has and the others never have.
func (g *generator) ownProperty(name string, variants []*schema) string {
	for _, property := range g.schema(name).Required {
		isOwn := !slices.ContainsFunc(variants, func(other *schema) bool {
			return other.refName() != name && g.schema(other.refName()).Properties[property] != nil
		})
		if isOwn {
			return property
		}
	}
	return ""
}

// walk notes each Go type that a schema leads to.
func (g *generator) walk(name string, seen map[string]bool, done map[string]bool) {
	if done[name] {
		return
	}
	done[name] = true
	seen[g.typeName(name)] = true
	current := g.schema(name)
	for _, property := range sortedKeys(current.Properties) {
		if !current.Properties[property].Deprecated {
			g.walkValue(current.Properties[property], seen, done)
		}
	}
}

func (g *generator) walkValue(s *schema, seen, done map[string]bool) {
	if s == nil {
		return
	}
	if s.Ref != "" {
		g.walk(s.refName(), seen, done)
	}
	for _, variant := range slices.Concat(s.AnyOf, s.OneOf, []*schema{s.Items}) {
		g.walkValue(variant, seen, done)
	}
	var item schema
	if json.Unmarshal(s.AdditionalProperties, &item) == nil {
		g.walkValue(&item, seen, done)
	}
}

// structure writes the type of a schema.
func (g *generator) structure(schemaName string) string {
	name, s := g.typeName(schemaName), g.schema(schemaName)
	var out strings.Builder
	var unionFields []unionField
	isID := func(property string) bool { return g.names.field(schemaName+"."+property, property).name == "ID" }

	if s.Properties == nil {
		g.fail("the generator doesn't support the schema %s", schemaName)
	}
	tag, isVariant := g.variants[schemaName]
	fmt.Fprintf(&out, "type %s struct {\n", name)
	declared := map[string]string{}
	item, isPage := g.pages[schemaName]
	if isPage {
		fmt.Fprintf(&out, "Page[%s]\n", item)
	}
	for _, property := range s.fields(isID) {
		place := schemaName + "." + property
		if isVariant && property == tag.field || isPage && slices.Contains(pageFields, property) {
			continue
		}
		value := s.Properties[property]
		named := g.names.field(place, property)
		if other, taken := declared[named.name]; taken {
			g.fail("%s and %s.%s have the same name", place, schemaName, other)
		}
		declared[named.name] = property
		goType, jsonTag := g.fieldType(place, name, property, s)
		out.WriteString(comment(value.Description + defaultText(value, g.sent[name])))
		if named.embed {
			if goType != named.name {
				g.fail("%s has the type %s, so it can't be embedded as %s", place, goType, named.name)
			}
			fmt.Fprintf(&out, "%s `json:%q`\n", goType, jsonTag)
			continue
		}
		fmt.Fprintf(&out, "%s %s `json:%q`\n", named.name, goType, jsonTag)
		if union := strings.TrimPrefix(goType, "[]"); g.unions[union] != nil {
			unionFields = append(unionFields, unionField{name: named.name, property: property, union: union, isList: goType != union})
		}
	}
	out.WriteString("}\n\n")
	if isVariant {
		if len(unionFields) > 0 {
			g.fail("the generator doesn't support a union in %s, which is part of a union", schemaName)
		}
		out.WriteString(marshalVariant(name, tag, g.names.exported(tag.field)))
	}
	if len(unionFields) > 0 {
		out.WriteString(unmarshalUnions(name, unionFields))
	}
	return out.String()
}

// fieldType returns the type of a field and its JSON tag.
func (g *generator) fieldType(place, structName, property string, s *schema) (goType, jsonTag string) {
	goType, nullable := g.goType(place, s.Properties[property])
	required := slices.Contains(s.Required, property)
	hasOwnZero := strings.HasPrefix(goType, "[]") || strings.HasPrefix(goType, "map[") || goType == "any" ||
		goType == "Secret" || goType == "CredentialSecret" || g.unions[goType] != nil
	pointer := func() string {
		if hasOwnZero {
			return goType
		}
		return "*" + goType
	}
	if !g.sent[structName] {
		if nullable {
			return pointer(), property
		}
		return goType, property
	}
	switch {
	case required && !nullable:
		return goType, property
	case required && hasOwnZero && goType != "any":
		g.fail("the generator doesn't support %s, a required list or map that can be null", place)
		return goType, property
	case required:
		return pointer(), property
	}
	if nullable && g.replaced[structName] {
		clears, decided := g.names.nullable[place]
		if !decided {
			g.fail("[nullable] doesn't say whether null in %s means something else than leaving it out", place)
		}
		g.names.use("nullable", place)
		if clears {
			return "Nullable[" + goType + "]", property + ",omitzero"
		}
	}
	return pointer(), property + ",omitzero"
}

// pageFields are what every page has. The caller knows the limit and the offset already.
var pageFields = []string{"items", "limit", "offset", "total_count"}

type unionField struct {
	name, property, union string
	isList                bool
}

func marshalVariant(name string, tag tag, field string) string {
	return fmt.Sprintf(`// MarshalJSON adds the %[2]s that tells the variants apart.
func (v %[1]s) MarshalJSON() ([]byte, error) {
	type plain %[1]s
	return json.Marshal(struct {
		%[4]s string `+"`json:%[2]q`"+`
		plain
	}{%[3]q, plain(v)})
}

`, name, tag.field, tag.value, field)
}

func unmarshalUnions(name string, fields []unionField) string {
	var raw, read strings.Builder
	for _, field := range fields {
		rawType, call := "json.RawMessage", "read"+field.union+"(raw."+field.name+")"
		if field.isList {
			rawType, call = "[]json.RawMessage", "readVariants(raw."+field.name+", read"+field.union+")"
		}
		fmt.Fprintf(&raw, "%s %s `json:%q`\n", field.name, rawType, field.property)
		fmt.Fprintf(&read, "if v.%s, err = %s; err != nil {\nreturn err\n}\n", field.name, call)
	}
	return fmt.Sprintf(`// UnmarshalJSON finds the variant of each value that can have several shapes.
func (v *%[1]s) UnmarshalJSON(content []byte) error {
	type plain %[1]s
	raw := struct {
		*plain
		%[2]s}{plain: (*plain)(v)}
	err := unmarshal(content, &raw)
	if err != nil {
		return err
	}
	%[3]sreturn nil
}

`, name, raw.String(), read.String())
}

func (g *generator) unionCode(u *union) string {
	var out strings.Builder
	var list strings.Builder
	var own []string
	for _, member := range u.variants {
		own = append(own, strconv.Quote(member.value))
		fmt.Fprintf(&list, "//   - *[%s]\n", member.goType)
	}
	fmt.Fprintf(&list, "//   - *[Unknown%s]\n", u.name)
	fmt.Fprintf(&out, "// %[1]s is one of the following types:\n//\n%[2]stype %[1]s interface{ is%[1]s() }\n\n", u.name, list.String())
	for _, member := range u.variants {
		fmt.Fprintf(&out, "func (*%s) is%s() {}\n", member.goType, u.name)
	}
	fmt.Fprintf(&out, "func (*Unknown%[1]s) is%[1]s() {}\n\n", u.name)

	kindField, kindValue := "", ""
	if u.key != "" {
		kindField, kindValue = "Kind string\n", "Kind: kind, "
	}
	fmt.Fprintf(&out, `// Unknown%[1]s is a variant that this version of the SDK doesn't know.
type Unknown%[1]s struct {
	%[2]s// Raw is the value as Subimage sent it.
	Raw json.RawMessage
}

// MarshalJSON returns the value as Subimage sent it.
func (v Unknown%[1]s) MarshalJSON() ([]byte, error) { return json.Marshal(v.Raw) }

`, u.name, kindField)

	fmt.Fprintf(&out, "func read%[1]s(raw json.RawMessage) (%[1]s, error) {\nif isNull(raw) {\nreturn nil, nil\n}\nvar variant %[1]s\n", u.name)
	if u.key != "" {
		fmt.Fprintf(&out, "switch kind := kindOf(raw, %q); kind {\n", u.key)
	} else {
		fmt.Fprintf(&out, "switch ownFieldOf(raw, %s) {\n", strings.Join(own, ", "))
	}
	for _, member := range u.variants {
		fmt.Fprintf(&out, "case %q:\nvariant = new(%s)\n", member.value, member.goType)
	}
	fmt.Fprintf(&out, "default:\nreturn &Unknown%s{%sRaw: raw}, nil\n}\n", u.name, kindValue)
	if u.key == "" {
		// Nothing but its fields says which variant it is, so other fields mean another one.
		fmt.Fprintf(&out, "if unmarshal(raw, variant) != nil {\nreturn &Unknown%s{Raw: raw}, nil\n}\nreturn variant, nil\n}\n\n", u.name)
	} else {
		out.WriteString("return variant, unmarshal(raw, variant)\n}\n\n")
	}
	return out.String()
}

func (g *generator) enumCode(name string) string {
	var out strings.Builder
	fmt.Fprintf(&out, "// %s can have a value that this version of the SDK has no constant for.\ntype %s string\n\nconst (\n", name, name)
	for _, value := range g.enums[name] {
		fmt.Fprintf(&out, "%s%s %s = %q\n", name, g.names.exported(value), name, value)
	}
	out.WriteString(")\n\n")
	return out.String()
}

// types writes every type that the services need.
func (g *generator) types() string {
	code := map[string]string{}
	add := func(name, text string) {
		if existing, ok := code[name]; ok && withoutComments(existing) != withoutComments(text) {
			g.fail("[types] uses %s for schemas with different fields", name)
		}
		if _, ok := code[name]; !ok {
			code[name] = text
		}
	}
	// A variant must be known before its type is written, and any type can lead to one.
	// The errors of this first pass come again in the second one.
	errs := g.errs
	schemas := []string{}
	for _, name := range sortedKeys(g.spec.Components.Schemas) {
		goType := g.names.types[name]
		if (g.sent[goType] || g.received[goType]) && goType != "Page" && goType != "-" {
			schemas = append(schemas, name)
			g.structure(name)
		}
	}
	g.errs = errs
	for _, name := range schemas {
		goType, s := g.names.types[name], g.schema(name)
		if s.Enum != nil {
			g.addValues(goType, s.Enum)
			continue
		}
		add(goType, typeComment(goType, s.Description)+g.structure(name))
	}
	for _, e := range g.names.enums {
		g.addValues(e.name, e.values)
		if len(g.enums[e.name]) == 0 {
			g.fail("[enums] has %s, but the specification gives no values for it", e.name)
		}
	}
	for _, name := range sortedKeys(g.enums) {
		add(name, g.enumCode(name))
	}
	for _, name := range sortedKeys(g.unions) {
		add(name, g.unionCode(g.unions[name]))
	}
	var out strings.Builder
	for _, name := range sortedKeys(code) {
		out.WriteString(code[name])
	}
	return out.String()
}

func withoutComments(code string) string {
	lines := strings.Split(code, "\n")
	return strings.Join(slices.DeleteFunc(lines, func(line string) bool { return strings.HasPrefix(line, "//") }), "\n")
}

func generate(spec *specification, names *names) (map[string][]byte, error) {
	g := &generator{
		spec: spec, names: names,
		sent: map[string]bool{}, received: map[string]bool{}, replaced: map[string]bool{},
		enums: map[string][]string{}, unions: map[string]*union{}, variants: map[string]tag{},
		pages: map[string]string{},
	}
	services := g.services()
	types := g.types()
	for _, name := range sortedKeys(spec.Components.Schemas) {
		goType, named := names.types[name]
		if !named {
			g.fail("[types] has no name for the schema %s", name)
		} else if goType == "-" {
			names.use("type", name)
		}
	}
	for _, line := range sortedKeys(names.unused) {
		g.fail("names.txt has the %s, which the specification doesn't need", line)
	}
	if len(g.errs) > 0 {
		return nil, errors.Join(g.errs...)
	}
	files := map[string][]byte{}
	for name, code := range map[string]string{"services.gen.go": services, "types.gen.go": types} {
		formatted, err := formatFile(code)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		files[name] = formatted
	}
	return files, nil
}
