package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// oneStatus leaves out a range, such as 4XX.
var oneStatus = regexp.MustCompile(`^[1-5][0-9]{2}$`)

// call is one method with what the specification says about its operation.
type call struct {
	*method
	*operation

	ids       []string    // The arguments that fill in the path.
	query     [][2]string // Each required query parameter, and its argument.
	body      string
	paramsAre string // What the type of params is, or empty without params.
	response  *schema
	accept    string
	// textErrors are the statuses of the errors that are plain text.
	textErrors []string
	// answerText is a text that is always in the response: the ID of an item, or a message.
	answerText string
	// mayBeEmpty is for a response without a field that is always there.
	mayBeEmpty bool
}

// services writes the Client and a type for each group of operations.
func (g *generator) services() string {
	operations := g.spec.operations()
	var calls []*call
	named := map[string]bool{}
	for _, method := range g.names.methods {
		operation, ok := operations[method.operationID]
		if !ok {
			g.fail("[operations] has %s, which the specification doesn't have, or has as deprecated", method.operationID)
			continue
		}
		g.names.use("operation", method.operationID)
		if full := method.service + "." + method.name; named[full] {
			g.fail("[operations] has %s twice", full)
		} else {
			named[full] = true
		}
		delete(operations, method.operationID)
		calls = append(calls, g.describe(method, operation))
	}
	for _, id := range sortedKeys(operations) {
		g.fail("[operations] has no name for %s: %s %s", id, operations[id].method, operations[id].path)
	}
	// The types depend on what requests and responses lead to, so this comes first.
	for _, call := range calls {
		g.reach(call)
	}

	var names []string
	for _, call := range calls {
		if !slices.Contains(names, call.service) {
			names = append(names, call.service)
		}
	}
	slices.Sort(names)
	var out strings.Builder
	out.WriteString("// Client calls one Subimage tenant. It's safe for concurrent use.\ntype Client struct {\n")
	for _, name := range names {
		fmt.Fprintf(&out, "%[1]s *%[1]sService\n", name)
	}
	out.WriteString("\nsender *sender\n}\n\nfunc clientOf(s *sender) *Client {\nreturn &Client{\n")
	for _, name := range names {
		fmt.Fprintf(&out, "%[1]s: &%[1]sService{s},\n", name)
	}
	out.WriteString("sender: s,\n}\n}\n\n")

	written := map[string]string{}
	for _, name := range names {
		fmt.Fprintf(&out, "// %[1]sService is the %[1]s field of a [Client].\ntype %[1]sService struct{ sender *sender }\n\n", name)
		for _, call := range calls {
			if call.service == name {
				out.WriteString(g.callCode(call, written))
			}
		}
	}
	return out.String()
}

func (g *generator) describe(m *method, o *operation) *call {
	c := &call{method: m, operation: o}
	optional := 0
	for _, parameter := range o.Parameters {
		place := m.operationID + "." + parameter.Name
		argument := g.argument(o, parameter)
		switch parameter.In {
		case "path":
			c.ids = append(c.ids, argument)
		case "query":
			if !parameter.Required {
				optional++
				continue
			}
			if goType, nullable := g.goType(place, parameter.Schema); goType != "string" || nullable {
				g.fail("the generator doesn't support %s, a required query parameter that isn't a string", place)
			}
			c.query = append(c.query, [2]string{parameter.Name, argument})
		case "header":
			if parameter.Name != "Idempotency-Key" && parameter.Name != "X-Scope-Id" {
				g.fail("the generator doesn't support the header %s", place)
			}
		default:
			g.fail("the generator doesn't support %s in %s", place, parameter.In)
		}
	}
	if strings.Count(o.path, "{") != len(c.ids) {
		g.fail("%s doesn't have a parameter for each ID in %s", m.operationID, o.path)
	}
	// The path gives the order of the arguments.
	slices.SortFunc(c.ids, func(a, b string) int { return g.position(o, a) - g.position(o, b) })

	if o.RequestBody != nil {
		content, ok := o.RequestBody.Content["application/json"]
		if !ok || len(o.RequestBody.Content) != 1 || content.Schema.Ref == "" || !o.RequestBody.Required {
			g.fail("the generator doesn't support the request of %s", m.operationID)
		} else {
			c.body = content.Schema.refName()
			c.paramsAre = g.typeName(c.body)
		}
	}
	switch {
	case optional > 0 && c.body != "":
		g.fail("the generator doesn't support %s, which has a body and optional query parameters", m.operationID)
	case optional > 0 && m.params == "":
		g.fail("[operations] has no params for %s, which has optional query parameters", m.operationID)
	case optional == 0 && m.params != "":
		g.fail("[operations] has params for %s, which has no optional query parameters", m.operationID)
	case optional > 0:
		c.paramsAre = m.params
	}

	for _, status := range sortedKeys(o.Responses) {
		if !strings.HasPrefix(status, "2") {
			if _, ok := o.Responses[status].Content["text/plain"]; ok {
				if !oneStatus.MatchString(status) {
					g.fail("the generator doesn't support the response %s of %s, which is a text", status, m.operationID)
				}
				c.textErrors = append(c.textErrors, status)
			}
			continue
		}
		content := o.Responses[status].Content
		if c.response != nil || len(content) != 1 {
			g.fail("the generator doesn't support the responses of %s", m.operationID)
			continue
		}
		for mediaType, answer := range content {
			c.accept, c.response = mediaType, answer.Schema
		}
	}
	if c.response == nil {
		g.fail("%s has no response", m.operationID)
		c.response = &schema{}
	}
	if name := c.response.refName(); name != "" {
		answer := g.schema(name)
		c.mayBeEmpty = len(answer.Required) == 0
		for _, property := range answer.Required {
			isID := g.names.field(name+"."+property, property).name == "ID"
			if isID && answer.Properties[property].Type == "string" || g.names.types[name] == "-" && property == "message" {
				c.answerText = property
			}
		}
		for _, property := range sortedKeys(answer.Properties) {
			if g.names.types[name] == "-" && !slices.Contains(messageFields, property) {
				g.fail("[types] has no type for %s, but it has the field %s", name, property)
			}
		}
		if g.names.types[name] == "-" && c.answerText == "" {
			g.fail("[types] has no type for %s, but it doesn't always have a message", name)
		}
	}
	return c
}

// messageFields are the ones of a response that says nothing but that the call worked.
var messageFields = []string{"success", "message", "error"}

func (g *generator) argument(o *operation, p *parameter) string {
	place := o.ID + "." + p.Name
	if named, ok := g.names.fields[place]; ok && !isExported(named.name) {
		g.names.use("field", place)
		return named.name
	}
	return g.names.unexported(p.Name)
}

func (g *generator) position(o *operation, argument string) int {
	for _, parameter := range o.Parameters {
		if parameter.In == "path" && g.argument(o, parameter) == argument {
			return strings.Index(o.path, "{"+parameter.Name+"}")
		}
	}
	return -1
}

func (g *generator) reach(c *call) {
	if c.body != "" {
		g.walk(c.body, g.sent, map[string]bool{})
		if c.operation.method == "PUT" || c.operation.method == "PATCH" {
			g.walk(c.body, g.replaced, map[string]bool{})
		}
	}
	if c.item != "" {
		// The union of all items isn't part of the SDK.
		g.typeName(c.response.refName())
		g.walk(c.item, g.received, map[string]bool{})
		return
	}
	g.walkValue(c.response, g.received, map[string]bool{})
}

func (c *call) has(header string) bool {
	return slices.ContainsFunc(c.Parameters, func(p *parameter) bool { return p.In == "header" && p.Name == header })
}

func (c *call) queryParameter(name string) *parameter {
	at := slices.IndexFunc(c.Parameters, func(p *parameter) bool { return p.In == "query" && p.Name == name })
	if at < 0 {
		return nil
	}
	return c.Parameters[at]
}

// arguments returns what comes between the context and the options, with and without
// types.
func (c *call) arguments() (declared, passed string) {
	names := slices.Clone(c.ids)
	for _, required := range c.query {
		names = append(names, required[1])
	}
	if len(names) > 0 {
		passed = strings.Join(names, ", ") + ", "
		declared = strings.Join(names, ", ") + " string, "
	}
	if c.paramsAre != "" {
		passed += "params, "
		declared += "params *" + c.paramsAre + ", "
	}
	return declared, passed
}

func (c *call) literal() string {
	var out strings.Builder
	fmt.Fprintf(&out, "operation{\nmethod: %q,\ntemplate: %q,\n", c.operation.method, c.path)
	if len(c.ids) > 0 {
		fmt.Fprintf(&out, "ids: []string{%s},\n", strings.Join(c.ids, ", "))
	}
	if len(c.query) > 0 {
		out.WriteString("query: map[string]string{")
		for _, required := range c.query {
			fmt.Fprintf(&out, "%q: %s, ", required[0], required[1])
		}
		out.WriteString("},\n")
	}
	if c.params != "" {
		out.WriteString("params: params,\n")
	}
	if c.accept != "application/json" {
		fmt.Fprintf(&out, "accept: %q,\n", c.accept)
	}
	if len(c.textErrors) > 0 {
		fmt.Fprintf(&out, "textErrors: []int{%s},\n", strings.Join(c.textErrors, ", "))
	}
	if c.reads {
		out.WriteString("onlyReads: true,\n")
	}
	if c.answerText != "" {
		fmt.Fprintf(&out, "answerText: %q,\n", c.answerText)
	}
	if c.mayBeEmpty {
		out.WriteString("mayBeEmpty: true,\n")
	}
	if c.has("X-Scope-Id") {
		out.WriteString("takesScope: true,\n")
	}
	if c.has("Idempotency-Key") {
		out.WriteString("takesKey: true,\n")
	}
	out.WriteString("}")
	return out.String()
}

func (g *generator) callCode(c *call, written map[string]string) string {
	var out strings.Builder
	if c.params != "" {
		code := g.queryType(c)
		if existing, ok := written[c.params]; !ok {
			out.WriteString(code)
			written[c.params] = code
		} else if existing != code {
			g.fail("[operations] uses %s for operations with different parameters, such as %s", c.params, c.operationID)
		}
	}
	declared, passed := c.arguments()
	receiver := fmt.Sprintf("func (s *%sService) ", c.service)
	text := c.Description
	if !strings.HasPrefix(text, c.name+" ") {
		text = c.name + ": " + text
	}
	if note, ok := g.names.notes[c.operationID]; ok {
		text += "\n\n" + note
		g.names.use("note", c.operationID)
	}
	documentation := comment(text)
	body := "nil"
	if c.body != "" {
		body = "cmp.Or(params, new(" + c.paramsAre + "))"
	}

	pageType, item := g.page(c)
	isList := strings.HasPrefix(c.name, "List")
	if isList != (pageType != "") {
		g.fail("[operations] has %s.%s, but only a list has a name that starts with List", c.service, c.name)
		return ""
	}
	if isList {
		read := "wholeList"
		all := fmt.Sprintf("onePage(func() (*%s, error) {\nreturn s.%sPage(ctx, %soptions...)\n})", pageType, c.name, passed)
		limit := c.queryParameter("limit")
		loop := ""
		switch {
		case limit == nil:
		case c.queryParameter("offset") != nil:
			loop = "byOffset"
		case c.queryParameter("cursor") != nil:
			loop = "byCursor"
		}
		if loop != "" {
			read = "readPage"
			all = fmt.Sprintf("%s(params, %d, func(params *%s) (*%s, error) {\nreturn s.%sPage(ctx, %soptions...)\n})",
				loop, maximum(limit.Schema), c.params, pageType, c.name, passed)
		}
		if loop == "byCursor" {
			fmt.Fprintf(&out, "func (p *%s) next() *string { return p.NextCursor }\n\n", pageType)
		}
		fmt.Fprintf(&out, "%s//\n// It reads every page. [%sService.%sPage] reads one.\n", documentation, c.service, c.name)
		fmt.Fprintf(&out, "%s%s(ctx context.Context, %soptions ...RequestOption) iter.Seq2[%s, error] {\nreturn %s\n}\n\n", receiver, c.name, declared, item, all)
		fmt.Fprintf(&out, "// %[1]sPage reads one page of [%[2]sService.%[1]s].\n", c.name, c.service)
		fmt.Fprintf(&out, "%s%sPage(ctx context.Context, %soptions ...RequestOption) (*%s, error) {\nreturn %s[%s, %s](ctx, s.sender, %s, options)\n}\n\n",
			receiver, c.name, declared, pageType, read, pageType, item, c.literal())
		return out.String()
	}

	out.WriteString(documentation)
	signature := receiver + c.name + "(ctx context.Context, " + declared + "options ...RequestOption) "
	switch {
	case c.accept != "application/json":
		result := "json.RawMessage"
		if c.accept == "text/plain" {
			result = "string"
		}
		fmt.Fprintf(&out, "%s(%s, error) {\nvar result %s\nerr := s.sender.do(ctx, %s, %s, &result, options)\nreturn result, err\n}\n\n", signature, result, result, c.literal(), body)
	case c.response.Ref == "":
		g.fail("the generator doesn't support the response of %s", c.operationID)
	case g.typeName(c.response.refName()) == "-":
		fmt.Fprintf(&out, "%serror {\nreturn tell(ctx, s.sender, %s, %s, options)\n}\n\n", signature, c.literal(), body)
	case c.showsOnce != "":
		name := c.response.refName()
		secret := g.names.field(name+"."+c.showsOnce, c.showsOnce).name
		fmt.Fprintf(&out, "%s(*%[2]s, error) {\nresult, err := call[%[2]s](ctx, s.sender, %[3]s, %[4]s, options)\nif err == nil && result.%[5]s.IsZero() {\nerr = uncertain{ErrSecretLost}\n}\nreturn result, err\n}\n\n",
			signature, g.typeName(name), c.literal(), body, secret)
	default:
		result := g.refType(c.response.refName())
		fmt.Fprintf(&out, "%s(*%s, error) {\nreturn call[%s](ctx, s.sender, %s, %s, options)\n}\n\n", signature, result, result, c.literal(), body)
	}
	return out.String()
}

// fitsQuery reports whether the SDK can write a value in a query: a text, an integer, a
// boolean, or a list of them.
func (g *generator) fitsQuery(s *schema) bool {
	variants, _ := s.split()
	if len(variants) != 1 {
		return false
	}
	value := variants[0]
	if value.Type == "array" {
		value = value.Items
	}
	if name := value.refName(); name != "" {
		value = g.schema(name)
	}
	return slices.Contains([]string{"string", "integer", "boolean"}, value.Type)
}

// zeroMeansSomething reports whether 0 is allowed and isn't what the API uses anyway.
func zeroMeansSomething(s *schema) bool {
	variants, _ := s.split()
	minimum, limited := variants[0].Minimum.(float64)
	return (!limited || minimum <= 0) && s.Default != 0.0
}

func maximum(s *schema) int {
	variants, _ := s.split()
	if variants[0].Maximum == nil {
		return 0
	}
	return *variants[0].Maximum
}

// page returns the type of the page that a list answers with, and the type of its items.
func (g *generator) page(c *call) (pageType, item string) {
	if c.response.Ref == "" {
		return "", ""
	}
	name := c.response.refName()
	content := g.schema(name)
	if content.Properties["items"] == nil || !strings.HasPrefix(c.name, "List") {
		return "", ""
	}
	if c.item != "" {
		item = g.typeName(c.item)
	} else {
		list, _ := g.goType(name+".items", content.Properties["items"])
		item = strings.TrimPrefix(list, "[]")
	}
	goType := g.typeName(name)
	var others []string
	for _, property := range content.fields(func(string) bool { return false }) {
		if !slices.Contains(pageFields, property) {
			others = append(others, property)
		}
	}
	if (goType == "Page") != (len(others) == 0) {
		g.fail("[types] says %s for the list %s, which has these other fields: %q", goType, name, others)
	}
	if goType == "Page" {
		return "Page[" + item + "]", item
	}
	g.pages[name] = item
	return goType, item
}

// queryType writes the type of the optional query parameters of an operation.
func (g *generator) queryType(c *call) string {
	var out strings.Builder
	limit, offset, cursor := c.queryParameter("limit"), c.queryParameter("offset"), c.queryParameter("cursor")
	isPaged := limit != nil && (offset != nil || cursor != nil)
	fmt.Fprintf(&out, "// %[1]s has optional parameters. A field with its zero value isn't sent.\ntype %[1]s struct {\n", c.params)
	for _, parameter := range c.Parameters {
		if parameter.In != "query" || parameter.Required {
			continue
		}
		goType, _ := g.goType(c.operationID+"."+parameter.Name, parameter.Schema)
		isPosition := isPaged && (parameter.Name == "limit" || parameter.Name == "offset")
		switch {
		case !g.fitsQuery(parameter.Schema):
			g.fail("the generator doesn't support %s, a query parameter of the type %s", c.operationID+"."+parameter.Name, goType)
		case goType == "bool", goType == "int" && !isPosition && zeroMeansSomething(parameter.Schema):
			goType = "*" + goType
		}
		text := parameter.Description + defaultText(parameter.Schema, true)
		if isPaged && parameter.Name == "limit" {
			unset := "every item"
			if parameter.Schema.Default != nil {
				unset = fmt.Sprintf("%v items", parameter.Schema.Default)
			}
			text = fmt.Sprintf("Number of items in a page, at most %d. Without it, a single page has %s, and a method that reads every page uses the largest number.",
				maximum(parameter.Schema), unset)
		}
		name := g.names.field(c.operationID+"."+parameter.Name, parameter.Name).name
		fmt.Fprintf(&out, "%s%s %s `query:%q`\n", comment(text), name, goType, parameter.Name)
	}
	out.WriteString("}\n\n")
	if isPaged && offset != nil {
		fmt.Fprintf(&out, "func (p *%s) offsets() (limit, offset *int) { return &p.Limit, &p.Offset }\n\n", c.params)
	} else if isPaged {
		fmt.Fprintf(&out, "func (p *%s) position() (limit *int, cursor *string) { return &p.Limit, &p.Cursor }\n\n", c.params)
	}
	return out.String()
}
