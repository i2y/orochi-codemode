package connectgo

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/getkin/kin-openapi/openapi3"
)

// A schemaType is a type that describe writes for the REST APIs: the
// TypedDict of an object, the alias of a schema of the components that is
// not an object, such as an enum, or the TypedDict of the request of an
// operation.
type schemaType struct {
	api       *restAPI
	schema    *openapi3.Schema // nil for a request
	op        *operation       // for a request
	short     string           // its name before the names of all are given
	name      string           // in describe
	qualified string           // the API, a dot and the name, for a schema of the components
	alias     bool
}

// addAPIs adds the operations of the APIs to c, with the types that they
// reach, and gives the types their names.
func (c *catalog) addAPIs() {
	for _, r := range c.apis {
		for _, o := range r.ops {
			c.ops[o.name] = o
			c.ops[r.name+"."+o.method+" "+o.path] = o
			c.bare[o.method+" "+o.path] = append(c.bare[o.method+" "+o.path], o)
			c.opCount++
			hint := pascal(o.id)
			if o.id == o.method+" "+o.path {
				hint = pascal(strings.ToLower(o.method) + " " + o.path)
			}
			if len(o.params) > 0 || o.body != nil {
				t := &schemaType{api: r, op: o, short: hint + "Request"}
				c.requests[o] = t
				c.slist = append(c.slist, t)
			}
			for _, p := range o.params {
				c.register(r, p.schema, hint+pascal(p.key))
			}
			if o.body != nil {
				c.register(r, o.body.schema, hint+"Body")
			}
			if o.resultKind == resultJSON {
				c.register(r, o.result, hint+"Response")
			}
		}
	}
	c.nameSchemas()
	for _, r := range c.apis {
		for _, o := range r.ops {
			c.opText[o] = c.searchTextOp(o)
		}
	}
}

// register adds the objects that ref reaches, and the schemas of the
// components that are aliases, to the types; hint names an object that is
// not a schema of the components.
func (c *catalog) register(r *restAPI, ref *openapi3.SchemaRef, hint string) {
	c.walk(r, ref, hint, map[*openapi3.Schema]bool{})
}

func (c *catalog) walk(r *restAPI, ref *openapi3.SchemaRef, hint string, seen map[*openapi3.Schema]bool) {
	if ref == nil || ref.Value == nil {
		return
	}
	s := ref.Value
	if c.stypes[s] != nil || seen[s] {
		return
	}
	seen[s] = true
	name := r.schemas[s]
	if name == "" {
		name = refName(ref.Ref)
	}
	object := isObject(s)
	if object || name != "" && isAlias(s) {
		t := &schemaType{api: r, schema: s, short: cmp.Or(name, hint), alias: !object}
		if name != "" {
			t.qualified = r.name + "." + name
		}
		c.stypes[s] = t
		c.slist = append(c.slist, t)
		hint = pascal(t.short)
	}
	for _, p := range properties(s) {
		c.walk(r, p.schema, hint+pascal(p.key), seen)
	}
	c.walk(r, s.Items, hint+"Item", seen)
	for i, m := range slices.Concat(s.OneOf, s.AnyOf) {
		c.walk(r, m, hint+strconv.Itoa(i+1), seen)
	}
	c.walk(r, s.AdditionalProperties.Schema, hint+"Value", seen)
	if len(s.AllOf) == 1 && !object {
		c.walk(r, s.AllOf[0], hint, seen)
	}
}

// refName returns the name of the schema of the components that a $ref
// names, such as Pet for #/components/schemas/Pet.
func refName(ref string) string {
	for _, sep := range []string{"/schemas/", "/definitions/"} {
		if i := strings.LastIndex(ref, sep); i >= 0 && !strings.Contains(ref[i+len(sep):], "/") {
			return strings.NewReplacer("~1", "/", "~0", "~").Replace(ref[i+len(sep):])
		}
	}
	return ""
}

// isObject reports whether s has properties, its own or those of its allOf.
func isObject(s *openapi3.Schema) bool {
	if s == nil {
		return false
	}
	if len(s.Properties) > 0 {
		return true
	}
	return slices.ContainsFunc(s.AllOf, func(m *openapi3.SchemaRef) bool { return m != nil && isObject(m.Value) })
}

// isAlias reports whether a schema of the components is written as an
// alias, and not in each type that has it.
func isAlias(s *openapi3.Schema) bool {
	types := typesOf(s)
	return len(s.Enum) > 0 || s.Const != nil || len(s.OneOf) > 0 || len(s.AnyOf) > 0 ||
		slices.Contains(types, "array") || slices.Contains(types, "object")
}

func typesOf(s *openapi3.Schema) []string {
	if s.Type != nil && len(*s.Type) > 0 {
		return *s.Type
	}
	switch {
	case s.Items != nil:
		return []string{"array"}
	case s.AdditionalProperties.Schema != nil || s.AdditionalProperties.Has != nil || len(s.Properties) > 0:
		return []string{"object"}
	}
	return nil
}

// A prop is a property of an object.
type prop struct {
	key      string
	schema   *openapi3.SchemaRef
	required bool
}

// properties returns the properties of an object, with those of its allOf:
// the required ones first, in the order of required, then the others by
// name. (The order of the document is lost by then.)
func properties(s *openapi3.Schema) []prop {
	if !isObject(s) {
		return nil
	}
	schemas := map[string]*openapi3.SchemaRef{}
	var required []string
	var add func(*openapi3.Schema, int)
	add = func(s *openapi3.Schema, depth int) {
		if s == nil || depth > 16 {
			return
		}
		for _, m := range s.AllOf {
			if m != nil {
				add(m.Value, depth+1)
			}
		}
		for _, k := range s.Required {
			if !slices.Contains(required, k) {
				required = append(required, k)
			}
		}
		maps.Copy(schemas, s.Properties)
	}
	add(s, 0)
	var out []prop
	for _, k := range required {
		out = append(out, prop{k, schemas[k], true})
	}
	for _, k := range slices.Sorted(maps.Keys(schemas)) {
		if !slices.Contains(required, k) {
			out = append(out, prop{k, schemas[k], false})
		}
	}
	return out
}

// nameSchemas gives the types their names in describe: their own, unless
// two types or a message or an enum have it; then that of their API, an _
// and theirs.
func (c *catalog) nameSchemas() {
	taken := map[string]bool{}
	for _, n := range c.names {
		taken[n] = true
	}
	count := map[string]int{}
	for _, t := range c.slist {
		t.short = ident(t.short)
		count[t.short]++
	}
	for _, t := range c.slist {
		n := t.short
		if count[n] > 1 || taken[n] {
			n = t.api.name + "_" + n
		}
		for i, base := 2, n; taken[n]; i++ {
			n = base + "_" + strconv.Itoa(i)
		}
		taken[n] = true
		t.name = n
		c.snames[n] = t
		if t.qualified != "" {
			c.snames[t.qualified] = t
		}
	}
}

// pascal returns the words of s, its runs of letters and digits, each with
// its first letter in upper case, joined.
func pascal(s string) string {
	var b strings.Builder
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		r := []rune(w)
		r[0] = unicode.ToUpper(r[0])
		b.WriteString(string(r))
	}
	return b.String()
}

var pythonKeywords = []string{"False", "None", "True", "and", "as", "assert", "async", "await", "break", "class", "continue",
	"def", "del", "elif", "else", "except", "finally", "for", "from", "global", "if", "import", "in", "is", "lambda",
	"nonlocal", "not", "or", "pass", "raise", "return", "try", "while", "with", "yield"}

// ident returns s as a name of Python, with _ for what a name cannot have.
func ident(s string) string {
	b := []byte(s)
	for i, ch := range b {
		if !(ch == '_' || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9') {
			b[i] = '_'
		}
	}
	s = string(b)
	switch {
	case s == "":
		return "_"
	case s[0] >= '0' && s[0] <= '9':
		s = "_" + s
	case slices.Contains(pythonKeywords, s):
		s += "_"
	}
	return s
}

// isIdent reports whether s is a name of Python, which a TypedDict can have
// in its class.
func isIdent(s string) bool { return s != "" && ident(s) == s }

// pyType returns the Python type of the values of a schema, and a note on
// their form. It adds the types that it names to deps, if deps is not nil.
func (c *catalog) pyType(ref *openapi3.SchemaRef, deps *[]*schemaType) (string, string) {
	return c.pyTypeAt(ref, deps, 0)
}

func (c *catalog) pyTypeAt(ref *openapi3.SchemaRef, deps *[]*schemaType, depth int) (string, string) {
	if ref == nil || ref.Value == nil || depth > 16 {
		return "Any", ""
	}
	s := ref.Value
	if t := c.stypes[s]; t != nil {
		if deps != nil {
			*deps = append(*deps, t)
		}
		if !t.alias && (s.Nullable || s.Type.Includes("null")) {
			return t.name + " | None", ""
		}
		return t.name, ""
	}
	return c.inlineType(s, deps, depth)
}

// inlineType returns the Python type of s, written out.
func (c *catalog) inlineType(s *openapi3.Schema, deps *[]*schemaType, depth int) (string, string) {
	note := formatNote(s.Format)
	var alts []string
	switch {
	case len(s.Enum) > 0:
		alts = append(alts, literal(s.Enum))
	case s.Const != nil:
		alts = append(alts, literal([]any{s.Const}))
	case len(s.OneOf) > 0 || len(s.AnyOf) > 0:
		for _, m := range slices.Concat(s.OneOf, s.AnyOf) {
			t, _ := c.pyTypeAt(m, deps, depth+1)
			alts = append(alts, splitUnion(t)...)
		}
	case len(s.AllOf) == 1:
		t, n := c.pyTypeAt(s.AllOf[0], deps, depth+1)
		alts, note = append(alts, splitUnion(t)...), cmp.Or(note, n)
	default:
		for _, ty := range typesOf(s) {
			switch ty {
			case "string":
				alts = append(alts, "str")
			case "integer":
				alts = append(alts, "int")
			case "number":
				alts = append(alts, "float")
			case "boolean":
				alts = append(alts, "bool")
			case "null":
				alts = append(alts, "None")
			case "array":
				t, _ := c.pyTypeAt(s.Items, deps, depth+1)
				alts = append(alts, "list["+t+"]")
			case "object":
				t := "Any"
				if s.AdditionalProperties.Schema != nil {
					t, _ = c.pyTypeAt(s.AdditionalProperties.Schema, deps, depth+1)
				}
				alts = append(alts, "dict[str, "+t+"]")
			}
		}
	}
	if s.Nullable {
		alts = append(alts, "None")
	}
	return union(alts), note
}

// splitUnion returns the types of a union, such as A | list[B | C].
func splitUnion(t string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(t); i++ {
		switch {
		case t[i] == '[':
			depth++
		case t[i] == ']':
			depth--
		case depth == 0 && strings.HasPrefix(t[i:], " | "):
			out = append(out, t[start:i])
			start = i + 3
		}
	}
	return append(out, t[start:])
}

// union returns the union of alts, each once, with None last.
func union(alts []string) string {
	var out []string
	none := false
	for _, a := range alts {
		switch {
		case a == "Any":
			return "Any"
		case a == "None":
			none = true
		case !slices.Contains(out, a):
			out = append(out, a)
		}
	}
	if none {
		out = append(out, "None")
	}
	if len(out) == 0 {
		return "Any"
	}
	return strings.Join(out, " | ")
}

func formatNote(format string) string {
	switch format {
	case "date-time":
		return "an RFC 3339 time, such as 2026-01-02T15:04:05Z"
	case "date":
		return "a date, such as 2026-01-02"
	case "time":
		return "a time, such as 15:04:05"
	case "duration":
		return "an ISO 8601 duration, such as P1DT2H"
	case "byte":
		return "base64"
	}
	return ""
}

func literal(values []any) string {
	items := make([]string, len(values))
	for i, v := range values {
		items[i] = pyLiteral(v)
	}
	return "Literal[" + strings.Join(items, ", ") + "]"
}

// pyLiteral returns a value of JSON or YAML in Python.
func pyLiteral(v any) string {
	switch v := v.(type) {
	case nil:
		return "None"
	case bool:
		if v {
			return "True"
		}
		return "False"
	case string:
		return pyString(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case int, int64, uint64, json.Number:
		return fmt.Sprint(v)
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if e.Encode(v) != nil {
		return "Any"
	}
	return strings.TrimSpace(b.String())
}

// pyString returns s as a str of Python, in double quotes.
func pyString(s string) string {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.Encode(s)
	return strings.TrimSpace(b.String())
}

// A pyField is a key of a TypedDict.
type pyField struct {
	key, typ, note, doc string
	required            bool
}

// fields returns the keys of the TypedDict of t.
func (c *catalog) fields(t *schemaType, deps *[]*schemaType) []pyField {
	if t.op != nil {
		return c.requestFields(t.op, deps)
	}
	var out []pyField
	for _, p := range properties(t.schema) {
		typ, note := c.pyType(p.schema, deps)
		f := pyField{key: p.key, typ: typ, required: p.required}
		if p.schema != nil && p.schema.Value != nil {
			v := p.schema.Value
			notes := []string{note}
			if v.ReadOnly {
				notes = append(notes, "read-only")
			}
			if v.WriteOnly {
				notes = append(notes, "write-only")
			}
			if v.Deprecated {
				notes = append(notes, "deprecated")
			}
			if v.Default != nil {
				notes = append(notes, "default "+pyLiteral(v.Default))
			}
			f.note = joinNotes(notes...)
			if c.stypes[v] == nil { // a type has its description
				f.doc = oneLine(v.Description)
			}
		}
		out = append(out, f)
	}
	return out
}

var paramPlace = map[string]string{
	openapi3.ParameterInPath:   "in the path",
	openapi3.ParameterInQuery:  "in the query",
	openapi3.ParameterInHeader: "a header",
	openapi3.ParameterInCookie: "a cookie",
}

// requestFields returns the keys of the request of o: its parameters, then
// its body.
func (c *catalog) requestFields(o *operation, deps *[]*schemaType) []pyField {
	var out []pyField
	for _, p := range o.params {
		typ, note := c.pyType(p.schema, deps)
		notes := []string{paramPlace[p.in]}
		if p.json {
			notes[0] += ", in JSON"
		}
		notes = append(notes, note)
		if p.schema != nil && p.schema.Value != nil && p.schema.Value.Default != nil {
			notes = append(notes, "default "+pyLiteral(p.schema.Value.Default))
		}
		out = append(out, pyField{p.key, typ, joinNotes(notes...), oneLine(p.doc), p.required})
	}
	if b := o.body; b != nil {
		typ, note := "str", ""
		switch {
		case b.kind == bodyJSON:
			typ, note = c.pyType(b.schema, deps)
		case b.kind == bodyForm && b.schema != nil:
			typ, note = c.pyType(b.schema, deps)
		case b.kind == bodyForm:
			typ = "dict[str, Any]"
		}
		out = append(out, pyField{b.key, typ, joinNotes("the body, "+baseMedia(b.media), note), oneLine(b.doc), b.required})
	}
	return out
}

func joinNotes(notes ...string) string {
	return strings.Join(slices.DeleteFunc(slices.Clone(notes), func(n string) bool { return n == "" }), "; ")
}

// writeSchemaTypes writes the types in roots, and those that they reach,
// once each, in the order in which they are reached.
func (c *catalog) writeSchemaTypes(b *strings.Builder, roots []*schemaType) {
	seen := map[*schemaType]bool{}
	queue := slices.Clone(roots)
	for len(queue) > 0 {
		t := queue[0]
		queue = queue[1:]
		if seen[t] {
			continue
		}
		seen[t] = true
		b.WriteString("\n")
		var deps []*schemaType
		c.writeSchemaType(b, t, &deps)
		queue = append(queue, deps...)
	}
}

func (c *catalog) writeSchemaType(b *strings.Builder, t *schemaType, deps *[]*schemaType) {
	writeComment(b, "", schemaDoc(t))
	if t.alias {
		typ, note := c.inlineType(t.schema, deps, 0)
		line := t.name + " = " + typ
		if text := joinNotes(t.qualified, note); text != "" {
			line += "  # " + text
		}
		b.WriteString(line + "\n")
		return
	}
	tail := ""
	if t.qualified != "" {
		tail = "  # " + t.qualified
	}
	fields := c.fields(t, deps)
	line := func(f pyField, key, end string) string {
		typ := f.typ
		if !f.required {
			typ = "NotRequired[" + typ + "]"
		}
		l := "    " + key + ": " + typ + end
		if text := joinNote(f.note, f.doc); text != "" {
			l += "  # " + text
		}
		return l + "\n"
	}
	if !slices.ContainsFunc(fields, func(f pyField) bool { return !isIdent(f.key) }) {
		fmt.Fprintf(b, "class %s(TypedDict):%s\n", t.name, tail)
		if len(fields) == 0 {
			b.WriteString("    pass\n")
		}
		for _, f := range fields {
			b.WriteString(line(f, f.key, ""))
		}
		return
	}
	// A key that is not a name of Python, such as X-Request-ID, needs the
	// functional syntax.
	fmt.Fprintf(b, "%s = TypedDict(%s, {%s\n", t.name, pyString(t.name), tail)
	for _, f := range fields {
		b.WriteString(line(f, pyString(f.key), ","))
	}
	b.WriteString("})\n")
}

// schemaDoc returns the description of a type, or else its title, unless
// the title is only its name.
func schemaDoc(t *schemaType) string {
	if t.schema == nil {
		return ""
	}
	if doc := strings.TrimSpace(t.schema.Description); doc != "" {
		return doc
	}
	squash := func(s string) string {
		return strings.ToLower(strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return r
			}
			return -1
		}, s))
	}
	if title := strings.TrimSpace(t.schema.Title); squash(title) != squash(t.short) && squash(title) != squash(t.name) {
		return title
	}
	return ""
}

// effect says whether the calls of a method change something.
func effect(method string) string {
	switch method {
	case "GET", "HEAD", "OPTIONS", "TRACE", "QUERY":
		return "no side effects"
	case "PUT", "DELETE":
		return "idempotent"
	}
	return "may have side effects"
}

// restKind describes how o is called: its method and its path, under its
// server when full.
func (c *catalog) restKind(o *operation, full bool) string {
	where := o.path
	if full {
		where = strings.TrimSuffix(o.base.String(), "/") + o.path
	}
	k := o.method + " " + where + ", " + effect(o.method) + "."
	if o.deprecated {
		k += " Deprecated."
	}
	return k
}

// resultType returns the Python type of what a call of o returns.
func (c *catalog) resultType(o *operation, deps *[]*schemaType) string {
	switch o.resultKind {
	case resultJSON:
		t, _ := c.pyType(o.result, deps)
		return t
	case resultText:
		return "str"
	case resultNone:
		return "None"
	}
	return "Any"
}

// restSignature returns how a program calls o.
func (c *catalog) restSignature(o *operation) string {
	out := c.resultType(o, nil)
	if t := c.requests[o]; t != nil {
		return fmt.Sprintf("%s.call(%q, %s) -> %s", c.module, o.name, t.name, out)
	}
	return fmt.Sprintf("%s.call(%q) -> %s", c.module, o.name, out)
}

// describeOp returns an operation in Python: how to call it, and the types
// of its request and response.
func (c *catalog) describeOp(o *operation) string {
	var b strings.Builder
	writeComment(&b, "", o.doc)
	writeComment(&b, "", c.restKind(o, true))
	b.WriteString(c.restSignature(o) + "\n")
	var roots []*schemaType
	if t := c.requests[o]; t != nil {
		roots = append(roots, t)
	}
	c.resultType(o, &roots)
	c.writeSchemaTypes(&b, roots)
	return b.String()
}

// sentence returns s with a full stop at its end, if it has no other.
func sentence(s string) string {
	if s == "" || strings.ContainsAny(s[len(s)-1:], ".!?:") {
		return s
	}
	return s + "."
}

// describeAPI returns an API: its operations and how to call them, and the
// operations that it leaves out.
func (c *catalog) describeAPI(r *restAPI) string {
	var b strings.Builder
	head := r.name + colon(strings.TrimSpace(r.title+" "+r.version)) + ", REST at " + r.server
	if r.doc != "" {
		head += "\n\n" + r.doc
	}
	writeComment(&b, "", head)
	for _, o := range r.ops {
		b.WriteString("\n")
		writeComment(&b, "", strings.TrimSpace(sentence(firstLine(o.doc))+" "+c.restKind(o, false)))
		b.WriteString(c.restSignature(o) + "\n")
	}
	if len(r.skipped) > 0 {
		b.WriteString("\n")
		writeComment(&b, "", "The programs cannot call these operations:\n- "+strings.Join(r.skipped, "\n- "))
	}
	return b.String()
}

// operation returns the operation of a name: that of the API, a dot and the
// operationId, or the method and the path, after the name of the API and a
// dot or alone, if only one API has them.
func (c *catalog) operation(name string) *operation {
	if o, ok := c.ops[name]; ok {
		return o
	}
	if api, rest, ok := strings.Cut(name, "."); ok {
		if method, path, ok := strings.Cut(rest, " "); ok {
			if o, ok := c.ops[api+"."+strings.ToUpper(method)+" "+strings.TrimSpace(path)]; ok {
				return o
			}
		}
	}
	if method, path, ok := strings.Cut(name, " "); ok {
		if ops := c.bare[strings.ToUpper(method)+" "+strings.TrimSpace(path)]; len(ops) == 1 {
			return ops[0]
		}
	}
	return nil
}

// searchTextOp returns what search looks in for o: its name, its method and
// path, its description, the title of its API, its tags, and the names and
// descriptions of its parameters and of the properties of its body.
func (c *catalog) searchTextOp(o *operation) string {
	parts := []string{o.name, o.method + " " + o.path, o.doc, o.api.title, strings.Join(o.tags, " ")}
	for _, p := range o.params {
		parts = append(parts, p.key, p.doc)
	}
	if o.body != nil && o.body.schema != nil {
		for _, p := range properties(o.body.schema.Value) {
			parts = append(parts, p.key)
			if p.schema != nil && p.schema.Value != nil && c.stypes[p.schema.Value] == nil {
				parts = append(parts, p.schema.Value.Description)
			}
		}
	}
	return strings.ToLower(strings.Join(parts, "\n"))
}

// The JSON of the REST APIs in api.spec.
type (
	apiJSON struct {
		Name       string          `json:"name"`
		Title      string          `json:"title"`
		Version    string          `json:"version"`
		Server     string          `json:"server"`
		Doc        string          `json:"doc"`
		Operations []operationJSON `json:"operations"`
	}
	operationJSON struct {
		Name        string        `json:"name"`
		Method      string        `json:"method"`
		Path        string        `json:"path"`
		Server      string        `json:"server"`
		Doc         string        `json:"doc"`
		Idempotency string        `json:"idempotency"`
		Deprecated  bool          `json:"deprecated"`
		Parameters  []paramJSON   `json:"parameters"`
		Body        *bodySpecJSON `json:"body"`
		Response    string        `json:"response"`
	}
	paramJSON struct {
		Name     string `json:"name"`
		In       string `json:"in"`
		Type     string `json:"type"`
		Required bool   `json:"required"`
		Doc      string `json:"doc"`
	}
	bodySpecJSON struct {
		Name      string `json:"name"`
		MediaType string `json:"media_type"`
		Type      string `json:"type"`
		Required  bool   `json:"required"`
		Doc       string `json:"doc"`
	}
	schemaJSON struct {
		Doc       string            `json:"doc"`
		Qualified string            `json:"qualified,omitempty"`
		Type      string            `json:"type,omitempty"`
		Fields    []schemaFieldJSON `json:"fields,omitempty"`
	}
	schemaFieldJSON struct {
		Name     string `json:"name"`
		Type     string `json:"type"`
		Required bool   `json:"required"`
		Doc      string `json:"doc"`
	}
)

// specREST returns the REST APIs and their types in the JSON of api.spec.
func (c *catalog) specREST() ([]apiJSON, map[string]schemaJSON) {
	apis := []apiJSON{}
	for _, r := range c.apis {
		aj := apiJSON{Name: r.name, Title: r.title, Version: r.version, Server: r.server, Doc: r.doc, Operations: []operationJSON{}}
		for _, o := range r.ops {
			oj := operationJSON{Name: o.name, Method: o.method, Path: o.path, Server: o.base.String(), Doc: o.doc,
				Idempotency: strings.ReplaceAll(effect(o.method), " ", "_"), Deprecated: o.deprecated,
				Parameters: []paramJSON{}, Response: c.resultType(o, nil)}
			if oj.Idempotency == "may_have_side_effects" {
				oj.Idempotency = "unknown"
			}
			fields := c.requestFields(o, nil)
			for i, p := range o.params {
				oj.Parameters = append(oj.Parameters, paramJSON{Name: p.key, In: p.in, Type: fields[i].typ, Required: p.required, Doc: joinNote(fields[i].note, fields[i].doc)})
			}
			if b := o.body; b != nil {
				f := fields[len(fields)-1]
				oj.Body = &bodySpecJSON{Name: b.key, MediaType: baseMedia(b.media), Type: f.typ, Required: b.required, Doc: f.doc}
			}
			aj.Operations = append(aj.Operations, oj)
		}
		apis = append(apis, aj)
	}
	schemas := map[string]schemaJSON{}
	for _, t := range c.slist {
		if t.op != nil {
			continue
		}
		sj := schemaJSON{Doc: schemaDoc(t), Qualified: t.qualified}
		if t.alias {
			sj.Type, _ = c.inlineType(t.schema, nil, 0)
		} else {
			for _, f := range c.fields(t, nil) {
				sj.Fields = append(sj.Fields, schemaFieldJSON{Name: f.key, Type: f.typ, Required: f.required, Doc: joinNote(f.note, f.doc)})
			}
		}
		schemas[t.name] = sj
	}
	return apis, schemas
}
