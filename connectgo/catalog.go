package connectgo

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/i2y/orochi"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

// FilesFromSet returns the descriptors of a FileDescriptorSet in its binary
// form, for Config.Files: an image that buf build -o writes, or a set that
// protoc --include_source_info -o writes. Their comments describe the API to
// the model.
func FilesFromSet(set []byte) (*protoregistry.Files, error) {
	var fds descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(set, &fds); err != nil {
		return nil, fmt.Errorf("connectgo: the descriptor set: %w", err)
	}
	files, err := protodesc.FileOptions{AllowUnresolvable: true}.NewFiles(&fds)
	if err != nil {
		return nil, fmt.Errorf("connectgo: the descriptor set: %w", err)
	}
	return files, nil
}

// A catalog is the API that the programs see: the unary and
// server-streaming RPCs of the sources whose Schema is a Protobuf method,
// the messages and enums that they reach, the operations of the REST APIs
// of the sources, the types that they reach, and the functions of execute.
type catalog struct {
	module    string
	files     *protoregistry.Files
	services  []*service
	count     int                // of methods
	methods   map[string]*method // by procedure without its slash, and by full name
	functions []*function
	// types has the messages and enums that the methods reach, but for the
	// well-known types and map entries; names has their names in describe,
	// and byName their full names by those names and by their full names.
	types  map[protoreflect.FullName]protoreflect.Descriptor
	names  map[protoreflect.FullName]string
	byName map[string]protoreflect.FullName
	spec   string  // what api.spec returns, in JSON
	index  []entry // what api.search looks in

	apis    []*restAPI
	opCount int
	ops     map[string]*operation   // by name, and by the name of the API, a dot, the method and the path
	bare    map[string][]*operation // by the method and the path
	forward map[*restAPI][]string   // the headers of the MCP request that the calls carry
	// stypes has the types of the schemas that the operations reach,
	// requests those of their requests, and snames both by their names in
	// describe and by their qualified names; slist has them in order.
	stypes   map[*openapi3.Schema]*schemaType
	requests map[*operation]*schemaType
	snames   map[string]*schemaType
	slist    []*schemaType
}

type service struct {
	desc    protoreflect.ServiceDescriptor
	doc     string
	methods []*method
}

type method struct {
	spec    connect.Spec
	desc    protoreflect.MethodDescriptor
	doc     string
	in, out protoreflect.MessageType
	client  *connect.Client
	header  []string // of the MCP request, that the calls carry
}

// A function is a tool of ExecOptions.Tools, which the programs of execute
// call.
type function struct {
	name, signature, doc string
}

func newCatalog(sources []Source, tools []orochi.Tool, files *protoregistry.Files, module string) (*catalog, error) {
	c := &catalog{
		module:  module,
		files:   files,
		methods: map[string]*method{},
		types:   map[protoreflect.FullName]protoreflect.Descriptor{},
		names:   map[protoreflect.FullName]string{},
		byName:  map[string]protoreflect.FullName{},

		ops:      map[string]*operation{},
		bare:     map[string][]*operation{},
		forward:  map[*restAPI][]string{},
		stypes:   map[*openapi3.Schema]*schemaType{},
		requests: map[*operation]*schemaType{},
		snames:   map[string]*schemaType{},
	}
	byService := map[protoreflect.FullName]*service{}
	for _, src := range sources {
		if src.Client == nil && (len(src.Specs) > 0 || len(src.apis) == 0) {
			return nil, errors.New("connectgo: a Source has no Client")
		}
		for _, r := range src.apis {
			if slices.ContainsFunc(c.apis, func(x *restAPI) bool { return x.name == r.name }) {
				return nil, fmt.Errorf("connectgo: two APIs are named %s", r.name)
			}
			c.apis = append(c.apis, r)
			c.forward[r] = src.Header
		}
		for _, spec := range src.Specs {
			md, ok := spec.Schema.(protoreflect.MethodDescriptor)
			if !ok || spec.StreamType != connect.StreamTypeUnary && spec.StreamType != connect.StreamTypeServer {
				continue
			}
			sd, ok := md.Parent().(protoreflect.ServiceDescriptor)
			if !ok {
				continue
			}
			key := strings.TrimPrefix(spec.Procedure, "/")
			if _, ok := c.methods[key]; ok {
				return nil, fmt.Errorf("connectgo: two sources have the RPC %s", spec.Procedure)
			}
			s := byService[sd.FullName()]
			if s == nil {
				s = &service{desc: sd, doc: c.doc(sd)}
				byService[sd.FullName()] = s
				c.services = append(c.services, s)
			}
			m := &method{
				spec: spec, desc: md, doc: c.doc(md),
				in: messageType(md.Input()), out: messageType(md.Output()),
				client: src.Client, header: src.Header,
			}
			s.methods = append(s.methods, m)
			c.methods[key] = m
			c.methods[string(md.FullName())] = m
			c.count++
			c.reach(md.Input())
			c.reach(md.Output())
		}
	}
	for _, t := range tools {
		sig, doc := toolDoc(t)
		c.functions = append(c.functions, &function{name: t.Name, signature: module + "." + sig, doc: doc})
	}
	if c.count == 0 && len(c.functions) == 0 && len(c.apis) == 0 {
		return nil, errors.New("connectgo: no unary or server-streaming RPC of Protobuf, no operation of a REST API and no function, for the programs: register the handlers of a server before Server")
	}
	c.name()
	c.addAPIs()
	c.index = c.entries()
	spec, err := json.Marshal(c.specJSON())
	if err != nil {
		return nil, fmt.Errorf("connectgo: %w", err)
	}
	c.spec = string(spec)
	return c, nil
}

// messageType returns the generated type of md when there is one, as the
// handlers of the server take, and else a dynamic one.
func messageType(md protoreflect.MessageDescriptor) protoreflect.MessageType {
	if mt, err := protoregistry.GlobalTypes.FindMessageByName(md.FullName()); err == nil && mt.Descriptor() == md {
		return mt
	}
	return dynamicpb.NewMessageType(md)
}

// reach adds d to the types, with the messages and enums of its fields.
func (c *catalog) reach(d protoreflect.Descriptor) {
	if _, ok := c.types[d.FullName()]; ok {
		return
	}
	md, ok := d.(protoreflect.MessageDescriptor)
	if !ok {
		c.types[d.FullName()] = d
		return
	}
	if _, ok := wellKnown[md.FullName()]; ok {
		return
	}
	if !md.IsMapEntry() {
		c.types[md.FullName()] = md
	}
	fields := md.Fields()
	for i := range fields.Len() {
		fd := fields.Get(i)
		if fd.IsMap() {
			fd = fd.MapValue()
		}
		if e := fd.Enum(); e != nil {
			c.reach(e)
		} else if m := fd.Message(); m != nil {
			c.reach(m)
		}
	}
}

// name gives each type its name in describe: its name in its package, with
// _ for the dots of nested types, or its full name so when two types have
// the same one.
func (c *catalog) name() {
	short := func(d protoreflect.Descriptor) string {
		n := string(d.FullName())
		if pkg := d.ParentFile().Package(); pkg != "" {
			n = strings.TrimPrefix(n, string(pkg)+".")
		}
		return strings.ReplaceAll(n, ".", "_")
	}
	count := map[string]int{}
	for _, d := range c.types {
		count[short(d)]++
	}
	for full, d := range c.types {
		n := short(d)
		if count[n] > 1 {
			n = strings.ReplaceAll(string(full), ".", "_")
		}
		c.names[full] = n
		c.byName[n] = full
		c.byName[string(full)] = full
	}
}

// doc returns the comment of d in the .proto, from d's own file or else
// from c.files: the descriptors of generated code have no comments.
func (c *catalog) doc(d protoreflect.Descriptor) string {
	if text := comment(d.ParentFile().SourceLocations().ByDescriptor(d)); text != "" || c.files == nil {
		return text
	}
	if d2, err := c.files.FindDescriptorByName(d.FullName()); err == nil {
		return comment(d2.ParentFile().SourceLocations().ByDescriptor(d2))
	}
	return ""
}

func comment(loc protoreflect.SourceLocation) string {
	lines := strings.Split(strings.TrimSpace(cmp.Or(loc.LeadingComments, loc.TrailingComments)), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(l)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// lookup returns the method of a procedure, with or without its leading
// slash, or of a full name such as package.Service.Method, or else the
// operation of a name, such as petstore.getPetById.
func (c *catalog) lookup(name string) (*method, *operation, error) {
	name = strings.TrimSpace(name)
	if m, ok := c.methods[strings.TrimPrefix(name, "/")]; ok {
		return m, nil, nil
	}
	if o := c.operation(name); o != nil {
		return nil, o, nil
	}
	what := "RPC"
	if len(c.apis) > 0 {
		what = "RPC or operation"
	}
	short := name[strings.LastIndexAny(name, "/.")+1:]
	var near []string
	for _, s := range c.services {
		for _, m := range s.methods {
			if strings.EqualFold(string(m.desc.Name()), short) {
				near = append(near, m.spec.Procedure)
			}
		}
	}
	for _, r := range c.apis {
		for _, o := range r.ops {
			if strings.EqualFold(o.name, name) || strings.EqualFold(o.id, short) || strings.EqualFold(o.id, name) {
				near = append(near, o.name)
			}
		}
	}
	if len(near) > 0 {
		return nil, nil, fmt.Errorf("no %s %s: did you mean %s?", what, name, strings.Join(near, " or "))
	}
	if len(c.apis) > 0 {
		return nil, nil, fmt.Errorf("no RPC or operation %s: find them with %s.search", name, c.module)
	}
	return nil, nil, fmt.Errorf("no RPC %s: find the procedures with %s.search", name, c.module)
}

// toolDoc returns the signature of a tool in Python, and its description, as
// codemode.Describe takes them from its Description.
func toolDoc(t orochi.Tool) (signature, doc string) {
	doc = strings.TrimSpace(t.Description)
	if strings.HasPrefix(doc, t.Name+"(") {
		signature, doc, _ = strings.Cut(doc, "\n")
		lines := strings.Split(strings.TrimSpace(doc), "\n")
		for i, l := range lines {
			lines[i] = strings.TrimSpace(l)
		}
		return signature, strings.Join(lines, "\n")
	}
	return t.Name + "(" + strings.Join(t.Params, ", ") + ")", doc
}

// searchText returns what search looks in for m: its procedure, its
// description and that of its service, the names of its messages, and the
// names and descriptions of the fields of its request.
func (c *catalog) searchText(s *service, m *method) string {
	parts := []string{m.spec.Procedure, m.doc, s.doc, string(m.desc.Input().FullName()), string(m.desc.Output().FullName())}
	fields := m.desc.Input().Fields()
	for i := range fields.Len() {
		parts = append(parts, string(fields.Get(i).Name()), c.doc(fields.Get(i)))
	}
	return strings.Join(parts, "\n")
}

// A wellKnownType is the form of a well-known type in the JSON of Protobuf.
type wellKnownType struct {
	typ, note string
}

var wellKnown = map[protoreflect.FullName]wellKnownType{
	"google.protobuf.Any":         {"dict[str, Any]", `a message, with the URL of its type in "@type"`},
	"google.protobuf.Timestamp":   {"str", "an RFC 3339 time, such as 2026-01-02T15:04:05Z"},
	"google.protobuf.Duration":    {"str", "seconds with an s, such as 1.5s"},
	"google.protobuf.Struct":      {"dict[str, Any]", ""},
	"google.protobuf.Value":       {"Any", ""},
	"google.protobuf.ListValue":   {"list[Any]", ""},
	"google.protobuf.FieldMask":   {"str", "paths of fields in lowerCamelCase, joined by commas"},
	"google.protobuf.Empty":       {"dict", "empty"},
	"google.protobuf.BoolValue":   {"bool", ""},
	"google.protobuf.Int32Value":  {"int", ""},
	"google.protobuf.Int64Value":  {"int", ""},
	"google.protobuf.UInt32Value": {"int", ""},
	"google.protobuf.UInt64Value": {"int", ""},
	"google.protobuf.FloatValue":  {"float", ""},
	"google.protobuf.DoubleValue": {"float", ""},
	"google.protobuf.StringValue": {"str", ""},
	"google.protobuf.BytesValue":  {"str", "base64"},
}

// typeName returns the name of a message or an enum: its Python type when
// it is a well-known type, and else its name in describe, or its full name
// when full.
func (c *catalog) typeName(d protoreflect.Descriptor, full bool) string {
	if w, ok := wellKnown[d.FullName()]; ok {
		return w.typ
	}
	if d.FullName() == "google.protobuf.NullValue" {
		return "None"
	}
	if n, ok := c.names[d.FullName()]; ok && !full {
		return n
	}
	return string(d.FullName())
}

// fieldType returns the Python type of the values of fd in a program, and a
// note on their form.
func (c *catalog) fieldType(fd protoreflect.FieldDescriptor, full bool) (typ, note string) {
	if fd.IsMap() {
		v, note := c.valueType(fd.MapValue(), full)
		if fd.MapKey().Kind() != protoreflect.StringKind {
			note = strings.TrimSuffix("keys are "+fd.MapKey().Kind().String()+" as str; "+note, "; ")
		}
		return "dict[str, " + v + "]", note
	}
	typ, note = c.valueType(fd, full)
	switch {
	case fd.IsList():
		typ = "list[" + typ + "]"
	case fd.ContainingOneof() != nil:
		typ = "NotRequired[" + typ + "]"
		if o := fd.ContainingOneof(); !o.IsSynthetic() {
			var names []string
			for i := range o.Fields().Len() {
				names = append(names, string(o.Fields().Get(i).Name()))
			}
			note = strings.TrimSuffix("one of "+strings.Join(names, ", ")+"; "+note, "; ")
		}
	case fd.Message() != nil && typ != "Any":
		typ += " | None"
	}
	return typ, note
}

// valueType returns the Python type of one value of fd, and a note on its
// form.
func (c *catalog) valueType(fd protoreflect.FieldDescriptor, full bool) (typ, note string) {
	switch fd.Kind() {
	case protoreflect.BoolKind:
		return "bool", ""
	case protoreflect.StringKind:
		return "str", ""
	case protoreflect.BytesKind:
		return "str", "base64"
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return "float", ""
	case protoreflect.EnumKind:
		return c.typeName(fd.Enum(), full), ""
	case protoreflect.MessageKind, protoreflect.GroupKind:
		if w, ok := wellKnown[fd.Message().FullName()]; ok {
			return w.typ, w.note
		}
		return c.typeName(fd.Message(), full), ""
	}
	return "int", ""
}

// kind describes how m is called.
func kind(m *method) string {
	k := "Unary"
	if m.spec.StreamType == connect.StreamTypeServer {
		k = "Server-streaming"
	}
	switch m.spec.IdempotencyLevel {
	case connect.IdempotencyNoSideEffects:
		return k + ", no side effects."
	case connect.IdempotencyIdempotent:
		return k + ", idempotent."
	}
	return k + ", may have side effects."
}

// signature returns how a program calls m.
func (c *catalog) signature(m *method) string {
	out := c.typeName(m.desc.Output(), false)
	if m.spec.StreamType == connect.StreamTypeServer {
		return fmt.Sprintf("%s.call(%q, %s, limit=None) -> list[%s]", c.module, m.spec.Procedure, c.typeName(m.desc.Input(), false), out)
	}
	return fmt.Sprintf("%s.call(%q, %s) -> %s", c.module, m.spec.Procedure, c.typeName(m.desc.Input(), false), out)
}

// describe returns an RPC, a service, a message or an enum, an operation,
// a REST API or a type of one, or a function in Python. Of the types that a
// response or a type reaches, it writes the nearest, and names the others.
func (c *catalog) describe(name string) (string, error) {
	name = strings.TrimSpace(name)
	if m, ok := c.methods[strings.TrimPrefix(name, "/")]; ok {
		var b strings.Builder
		writeComment(&b, "", m.doc)
		writeComment(&b, "", kind(m))
		b.WriteString(c.signature(m) + "\n")
		c.writeTypes(&b, []protoreflect.Descriptor{m.desc.Input()}, []protoreflect.Descriptor{m.desc.Output()})
		return b.String(), nil
	}
	if o := c.operation(name); o != nil {
		return c.describeOp(o), nil
	}
	for _, s := range c.services {
		if string(s.desc.FullName()) != name && string(s.desc.Name()) != name {
			continue
		}
		var b strings.Builder
		writeComment(&b, "", string(s.desc.FullName())+colon(s.doc))
		for _, m := range s.methods {
			b.WriteString("\n")
			writeComment(&b, "", strings.TrimSpace(m.doc+" "+kind(m)))
			b.WriteString(c.signature(m) + "\n")
		}
		return b.String(), nil
	}
	for _, r := range c.apis {
		if r.name == name {
			return c.describeAPI(r), nil
		}
	}
	if full, ok := c.byName[name]; ok {
		var b strings.Builder
		c.writeTypes(&b, nil, []protoreflect.Descriptor{c.types[full]})
		return strings.TrimPrefix(b.String(), "\n"), nil
	}
	if t, ok := c.snames[name]; ok {
		var b strings.Builder
		c.writeSchemaTypes(&b, nil, []*schemaType{t})
		return strings.TrimPrefix(b.String(), "\n"), nil
	}
	for _, f := range c.functions {
		if f.name == name || f.name == strings.TrimPrefix(name, c.module+".") {
			var b strings.Builder
			writeComment(&b, "", f.doc)
			b.WriteString(f.signature + "\n")
			return b.String(), nil
		}
	}
	if len(c.apis) > 0 {
		return "", fmt.Errorf("no RPC, service, message, enum, operation, REST API, type or function %s: find them with %s.search", name, c.module)
	}
	return "", fmt.Errorf("no RPC, service, message, enum or function %s: find them with %s.search", name, c.module)
}

// describeMax is the length in bytes of the types of a response after which
// describe starts no other, and only names the rest: a response of a large
// API reaches dozens of types, of which a program reads a few fields. It is a
// length and not a depth, since the first type of many responses only wraps
// the one that matters, as ListOrdersResponse does the orders.
const describeMax = 2000

// writeNearest writes the types in request and all those that they reach,
// which a program needs to make a request, and those in response and the
// nearest of those that they reach, until these have describeMax bytes. Each
// is written once, in the order in which they are reached, and a comment
// names those that are left out. write writes a type and returns the types
// that it names; name returns the name of a type, which no other has.
func writeNearest[T any](b *strings.Builder, module string, request, response []T, write func(*strings.Builder, T) []T, name func(T) string) {
	needed := map[string]bool{}
	for queue := slices.Clone(request); len(queue) > 0; queue = queue[1:] {
		if n := name(queue[0]); !needed[n] {
			needed[n] = true
			queue = append(queue, write(new(strings.Builder), queue[0])...)
		}
	}
	size := 0 // of the types that only the response reaches
	seen := map[string]bool{}
	var left []string
	for queue := slices.Concat(request, response); len(queue) > 0; queue = queue[1:] {
		n := name(queue[0])
		if seen[n] {
			continue
		}
		seen[n] = true
		if !needed[n] && size >= describeMax {
			left = append(left, n)
			continue
		}
		b.WriteString("\n")
		start := b.Len()
		queue = append(queue, write(b, queue[0])...)
		if !needed[n] {
			size += b.Len() - start
		}
	}
	if len(left) > 0 {
		b.WriteString("\n")
		writeComment(b, "", module+".describe(name) gives each of the types that are not here: "+strings.Join(left, ", "))
	}
}

// writeTypes writes the messages and enums of a request and a response, and
// those that their fields reach, as writeNearest does.
func (c *catalog) writeTypes(b *strings.Builder, request, response []protoreflect.Descriptor) {
	reached := func(ds []protoreflect.Descriptor) []protoreflect.Descriptor {
		return slices.DeleteFunc(slices.Clone(ds), func(d protoreflect.Descriptor) bool { return c.types[d.FullName()] == nil })
	}
	writeNearest(b, c.module, reached(request), reached(response), func(b *strings.Builder, d protoreflect.Descriptor) []protoreflect.Descriptor {
		switch d := d.(type) {
		case protoreflect.EnumDescriptor:
			c.writeEnum(b, d)
		case protoreflect.MessageDescriptor:
			c.writeMessage(b, d)
			var deps []protoreflect.Descriptor
			fields := d.Fields()
			for i := range fields.Len() {
				fd := fields.Get(i)
				if fd.IsMap() {
					fd = fd.MapValue()
				}
				if e := fd.Enum(); e != nil {
					deps = append(deps, e)
				} else if m := fd.Message(); m != nil {
					deps = append(deps, m)
				}
			}
			return reached(deps)
		}
		return nil
	}, func(d protoreflect.Descriptor) string { return c.names[d.FullName()] })
}

func (c *catalog) writeMessage(b *strings.Builder, md protoreflect.MessageDescriptor) {
	writeComment(b, "", c.doc(md))
	fmt.Fprintf(b, "class %s(TypedDict):  # %s\n", c.names[md.FullName()], md.FullName())
	fields := md.Fields()
	if fields.Len() == 0 {
		b.WriteString("    pass\n")
	}
	for i := range fields.Len() {
		fd := fields.Get(i)
		typ, note := c.fieldType(fd, false)
		line := fmt.Sprintf("    %s: %s", fd.Name(), typ)
		if text := joinNote(note, oneLine(c.doc(fd))); text != "" {
			line += "  # " + text
		}
		b.WriteString(line + "\n")
	}
}

func (c *catalog) writeEnum(b *strings.Builder, ed protoreflect.EnumDescriptor) {
	writeComment(b, "", c.doc(ed))
	fmt.Fprintf(b, "%s = Literal[  # %s\n", c.names[ed.FullName()], ed.FullName())
	values := ed.Values()
	for i := range values.Len() {
		v := values.Get(i)
		line := fmt.Sprintf("    %q,", v.Name())
		if doc := oneLine(c.doc(v)); doc != "" {
			line += "  # " + doc
		}
		b.WriteString(line + "\n")
	}
	b.WriteString("]\n")
}

// writeComment writes text as comments, a line each.
func writeComment(b *strings.Builder, indent, text string) {
	if text == "" {
		return
	}
	for l := range strings.SplitSeq(text, "\n") {
		b.WriteString(strings.TrimRight(indent+"# "+l, " ") + "\n")
	}
}

// joinNote returns the note on the form of a field, then its description.
func joinNote(note, doc string) string {
	if note == "" || doc == "" {
		return note + doc
	}
	return note + ". " + doc
}

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}

// overviewMax is the number of RPCs above which the description of search
// lists the services without their RPCs.
const overviewMax = 40

// overview returns the services of the API, with their RPCs when they are
// few, the REST APIs, with their operations when they are few, and the
// functions, for the description of search.
func (c *catalog) overview() string {
	var b strings.Builder
	var has []string
	if len(c.services) > 0 || len(c.apis) == 0 {
		has = append(has, plural(len(c.services), "service")+" with "+plural(c.count, "RPC"))
	}
	if len(c.apis) > 0 {
		has = append(has, plural(len(c.apis), "REST API")+" with "+plural(c.opCount, "operation"))
	}
	if len(c.functions) > 0 {
		has = append(has, plural(len(c.functions), "function"))
	}
	if n := len(has); n > 1 {
		has[n-1] = "and " + has[n-1]
	}
	fmt.Fprintf(&b, "The API has %s.\n", strings.Join(has, ", "))
	many := c.count+c.opCount > overviewMax
	for _, s := range c.services {
		line := string(s.desc.FullName()) + colon(firstLine(s.doc))
		if many {
			fmt.Fprintf(&b, "- %s (%s)\n", line, plural(len(s.methods), "RPC"))
			continue
		}
		b.WriteString("\n" + line + "\n")
		for _, m := range s.methods {
			b.WriteString("- " + m.spec.Procedure + colon(firstLine(m.doc)) + "\n")
		}
	}
	for _, r := range c.apis {
		line := r.name + colon(r.title) + ", REST at " + r.server
		if many {
			fmt.Fprintf(&b, "- %s (%s)\n", line, plural(len(r.ops), "operation"))
			continue
		}
		b.WriteString("\n" + line + "\n")
		for _, o := range r.ops {
			head := o.name
			if o.id != o.method+" "+o.path {
				head += " (" + o.method + " " + o.path + ")"
			}
			b.WriteString("- " + head + colon(firstLine(o.doc)) + "\n")
		}
	}
	if len(c.functions) == 0 {
		return b.String()
	}
	b.WriteString("\nFunctions:\n")
	for _, f := range c.functions {
		if c.count+c.opCount+len(c.functions) > overviewMax {
			b.WriteString("- " + f.name + "\n")
			continue
		}
		b.WriteString("- " + f.signature + colon(firstLine(f.doc)) + "\n")
	}
	return b.String()
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// The JSON of api.spec.
type (
	specJSON struct {
		Services  []serviceJSON          `json:"services"`
		Messages  map[string]messageJSON `json:"messages"`
		Enums     map[string]enumJSON    `json:"enums"`
		APIs      []apiJSON              `json:"apis"`
		Schemas   map[string]schemaJSON  `json:"schemas"`
		Functions []functionJSON         `json:"functions"`
	}
	functionJSON struct {
		Name      string `json:"name"`
		Signature string `json:"signature"`
		Doc       string `json:"doc"`
	}
	serviceJSON struct {
		Name    string       `json:"name"`
		Doc     string       `json:"doc"`
		Methods []methodJSON `json:"methods"`
	}
	methodJSON struct {
		Procedure   string `json:"procedure"`
		Name        string `json:"name"`
		Doc         string `json:"doc"`
		Streaming   bool   `json:"server_streaming"`
		Idempotency string `json:"idempotency"`
		Request     string `json:"request"`
		Response    string `json:"response"`
	}
	messageJSON struct {
		Doc    string      `json:"doc"`
		Fields []fieldJSON `json:"fields"`
	}
	fieldJSON struct {
		Name string `json:"name"`
		Type string `json:"type"`
		Doc  string `json:"doc"`
	}
	enumJSON struct {
		Doc    string      `json:"doc"`
		Values []valueJSON `json:"values"`
	}
	valueJSON struct {
		Name   string `json:"name"`
		Number int32  `json:"number"`
		Doc    string `json:"doc"`
	}
)

func (c *catalog) specJSON() specJSON {
	out := specJSON{Services: []serviceJSON{}, Messages: map[string]messageJSON{}, Enums: map[string]enumJSON{}, Functions: []functionJSON{}}
	out.APIs, out.Schemas = c.specREST()
	for _, f := range c.functions {
		out.Functions = append(out.Functions, functionJSON{f.name, f.signature, f.doc})
	}
	for _, s := range c.services {
		sj := serviceJSON{Name: string(s.desc.FullName()), Doc: s.doc}
		for _, m := range s.methods {
			idem := "unknown"
			switch m.spec.IdempotencyLevel {
			case connect.IdempotencyNoSideEffects:
				idem = "no_side_effects"
			case connect.IdempotencyIdempotent:
				idem = "idempotent"
			}
			sj.Methods = append(sj.Methods, methodJSON{
				Procedure:   m.spec.Procedure,
				Name:        string(m.desc.Name()),
				Doc:         m.doc,
				Streaming:   m.spec.StreamType == connect.StreamTypeServer,
				Idempotency: idem,
				Request:     c.typeName(m.desc.Input(), true),
				Response:    c.typeName(m.desc.Output(), true),
			})
		}
		out.Services = append(out.Services, sj)
	}
	for full, d := range c.types {
		switch d := d.(type) {
		case protoreflect.MessageDescriptor:
			mj := messageJSON{Doc: c.doc(d), Fields: []fieldJSON{}}
			fields := d.Fields()
			for i := range fields.Len() {
				fd := fields.Get(i)
				typ, note := c.fieldType(fd, true)
				mj.Fields = append(mj.Fields, fieldJSON{Name: string(fd.Name()), Type: typ, Doc: joinNote(note, c.doc(fd))})
			}
			out.Messages[string(full)] = mj
		case protoreflect.EnumDescriptor:
			ej := enumJSON{Doc: c.doc(d), Values: []valueJSON{}}
			values := d.Values()
			for i := range values.Len() {
				v := values.Get(i)
				ej.Values = append(ej.Values, valueJSON{Name: string(v.Name()), Number: int32(v.Number()), Doc: c.doc(v)})
			}
			out.Enums[string(full)] = ej
		}
	}
	return out
}

// colon returns ": " and text, or nothing when text is empty.
func colon(text string) string {
	if text == "" {
		return ""
	}
	return ": " + text
}
