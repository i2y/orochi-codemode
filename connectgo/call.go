package connectgo

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/i2y/orochi"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// DefaultMaxMessages is the number of messages of a server stream above which
// a call that has no limit fails, when Config.MaxMessages is 0.
const DefaultMaxMessages = 1000

// api gives the programs the API, as the functions of a module.
type api struct {
	cat     *catalog
	max     int   // messages of a stream
	maxBody int64 // bytes of a response of a REST API; negative is no limit
}

// runKey keys the run of a program of execute in the context of its calls.
type runKey struct{}

type run struct {
	header http.Header // of the MCP request
}

// FromProgram reports whether ctx is that of an RPC that a program of the
// execute tool called, for the interceptors and handlers of the server.
// The calls of REST APIs leave this process, and carry no such mark.
func FromProgram(ctx context.Context) bool {
	_, ok := ctx.Value(runKey{}).(*run)
	return ok
}

// readTools returns the functions that read the API.
func (a *api) readTools() []orochi.Tool {
	return []orochi.Tool{{
		Name:        "spec",
		Description: `spec()` + "\n\n" + `Returns the API as a dict: "services", each with its "methods", "messages" and "enums" by their full names, "apis", the REST APIs, each with its "operations", "schemas", their types, by their names, and "functions".`,
		Call: func(context.Context, string) (string, error) {
			return a.cat.spec, nil
		},
	}, {
		Name:        "search",
		Description: fmt.Sprintf(`search(query="", limit=%d)`, searchLimit) + "\n\n" + `Returns the RPCs, operations and functions whose name, description or request fields have every word of query, in any case, as dicts of "name" and "doc", the first paragraph of the description. The best matches come first, at most limit of them; limit=None returns them all. The first one has "describe" too, the text that describe returns for it, unless that is very long.`,
		Params:      []string{"query", "limit"},
		Call: func(_ context.Context, args string) (string, error) {
			var in struct {
				Query *string         `json:"query"`
				Limit json.RawMessage `json:"limit"`
			}
			if json.Unmarshal([]byte(args), &in) != nil {
				return "", errors.New("search takes a str of words")
			}
			var query string
			if in.Query != nil {
				query = *in.Query
			}
			limit := searchLimit
			if string(in.Limit) == "null" {
				limit = -1
			} else if in.Limit != nil && (json.Unmarshal(in.Limit, &limit) != nil || limit < 0) {
				return "", errors.New("limit is the number of results to return: an int, 0 or more, or None for all of them")
			}
			b, err := json.Marshal(a.cat.search(query, limit))
			return string(b), err
		},
	}, {
		Name:        "describe",
		Description: `describe(name)` + "\n\n" + `Returns an RPC, with the messages and enums of its request and response, a service, a message or an enum, an operation of a REST API, with the types of its request and response, a REST API or a type, or a function, in Python. The types deep in a large response are only named: describe takes their names. name is a procedure, such as "/package.Service/Method", a full name, or the name of an operation, such as "petstore.getPetById", of a REST API, of a type or of a function.`,
		Params:      []string{"name"},
		Call: func(_ context.Context, args string) (string, error) {
			var in struct {
				Name string `json:"name"`
			}
			if json.Unmarshal([]byte(args), &in) != nil || in.Name == "" {
				return "", errors.New(`describe takes the name of an RPC, such as "/package.Service/Method", or of a service, a message, an enum, an operation, a REST API, a type or a function`)
			}
			text, err := a.cat.describe(in.Name)
			if err != nil {
				return "", err
			}
			b, err := json.Marshal(text) // a str, even if the text were JSON
			return string(b), err
		},
	}}
}

// callTool returns the function that calls the RPCs.
func (a *api) callTool() orochi.Tool {
	return orochi.Tool{
		Name: "call",
		Description: `call(procedure, request=None, **fields)` + "\n\n" +
			`Calls an RPC, such as "/package.Service/Method", and returns its response as a dict, or, for a server-streaming RPC, a list of its responses until the stream ends or, with limit=n, the first n. The request is a dict, its fields as keywords, or both; the keywords procedure and request, and limit for a stream, are those of call. A failed call raises ToolError, whose message starts with the code of the error, such as "not_found: ...". ` +
			`An operation of a REST API, such as "petstore.getPetById", is called the same way: its request has its parameters by their names, and its body as "body"; it returns the JSON of the response, or its text as a str, and a failed call raises ToolError, whose message starts with the HTTP status, such as "HTTP 404 Not Found: ...".`,
		Params: []string{"procedure", "request"},
		Call:   a.call,
	}
}

func (a *api) call(ctx context.Context, args string) (string, error) {
	var in map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &in); err != nil {
		return "", err
	}
	var procedure string
	if json.Unmarshal(in["procedure"], &procedure) != nil || procedure == "" {
		return "", errors.New(`call takes the procedure of an RPC first, such as "/package.Service/Method", or the name of an operation`)
	}
	delete(in, "procedure")
	m, o, err := a.cat.lookup(procedure)
	if err != nil {
		return "", err
	}
	if o != nil {
		return a.callOperation(ctx, o, in)
	}
	limit := -1
	if raw, ok := in["limit"]; ok && m.spec.StreamType == connect.StreamTypeServer {
		delete(in, "limit")
		if string(raw) != "null" && (json.Unmarshal(raw, &limit) != nil || limit < 0) {
			return "", errors.New("limit is the number of messages to take from the stream: an int, 0 or more")
		}
	}
	req, err := m.request(in)
	if err != nil {
		return "", err
	}
	ctx, info := connect.NewClientContext(ctx)
	if r, ok := ctx.Value(runKey{}).(*run); ok {
		for _, k := range m.header {
			if vs := r.header.Values(k); len(vs) > 0 {
				info.RequestHeader().SetValues(k, slices.Clone(vs))
			}
		}
	}
	res := m.out.New().Interface()
	if m.spec.StreamType == connect.StreamTypeUnary {
		if err := m.client.CallUnary(ctx, m.spec, req, res); err != nil {
			return "", callError(err)
		}
		b, err := appendMessage(nil, res.ProtoReflect())
		return string(b), err
	}
	stream, err := m.client.CallServerStream(ctx, m.spec, req)
	if err != nil {
		return "", callError(err)
	}
	defer stream.Close()
	b := []byte{'['}
	for n := 0; limit < 0 || n < limit; n++ {
		err := stream.Receive(res)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", callError(err)
		}
		if limit < 0 && n == a.max {
			return "", fmt.Errorf("resource_exhausted: the stream sent more than %d messages: take the first ones with limit", a.max)
		}
		if n > 0 {
			b = append(b, ',')
		}
		if b, err = appendMessage(b, res.ProtoReflect()); err != nil {
			return "", err
		}
	}
	return string(append(b, ']')), nil
}

// protoErrorPrefix matches what protojson puts before the text of an error:
// the line and column are those of JSON that the program did not write.
// protojson writes a no-break space in place of some spaces, at random, so
// that no one depends on the text.
var protoErrorPrefix = regexp.MustCompile(`^proto:[ \x{00a0}]*(\(line \d+:\d+\):[ \x{00a0}]*)?`)

// request returns the request of m that has the fields in, the request dict
// of the program merged with the keywords.
func (m *method) request(in map[string]json.RawMessage) (proto.Message, error) {
	fields := map[string]json.RawMessage{}
	if raw, ok := in["request"]; ok && string(raw) != "null" {
		if json.Unmarshal(raw, &fields) != nil {
			return nil, fmt.Errorf("the request of %s is a dict of its fields", m.spec.Procedure)
		}
	}
	delete(in, "request")
	for k, v := range in {
		if _, ok := fields[k]; ok {
			return nil, fmt.Errorf("the field %s is in the request and a keyword", k)
		}
		fields[k] = v
	}
	b, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	req := m.in.New().Interface()
	if err := protojson.Unmarshal(b, req); err != nil {
		return nil, fmt.Errorf("the request of %s: %s: see describe(%q)", m.spec.Procedure, protoErrorPrefix.ReplaceAllString(err.Error(), ""), m.spec.Procedure)
	}
	return req, nil
}

// callError returns the error of a call for the program: "code: message",
// then the details of the error, if it has some, in JSON.
func callError(err error) error {
	var ce *connect.Error
	if !errors.As(err, &ce) || len(ce.Details()) == 0 {
		return err
	}
	b := []byte(ce.Error() + "\ndetails: [")
	for i, d := range ce.Details() {
		if i > 0 {
			b = append(b, ',')
		}
		msg, derr := connectproto.UnmarshalErrorDetail(d)
		if derr != nil {
			b = appendString(b, d.Type)
			continue
		}
		b = append(b, `{"@type":`...)
		b = appendString(b, d.Type)
		if fields, ferr := appendMessage(nil, msg.ProtoReflect()); ferr == nil && len(fields) > 2 && fields[0] == '{' {
			b = append(b, ',')
			b = append(b, fields[1:len(fields)-1]...)
		}
		b = append(b, '}')
	}
	return errors.New(string(append(b, ']')))
}

// appendMessage appends m in the JSON form of Protobuf, as a program gets it:
// with the names of the fields in the .proto, in their order, every field
// that is not in a oneof, a message that is not set as null, and 64-bit
// integers as numbers, which the program reads as ints, not as strs.
func appendMessage(b []byte, m protoreflect.Message) ([]byte, error) {
	md := m.Descriptor()
	if _, ok := wellKnown[md.FullName()]; ok {
		return appendWellKnown(b, m)
	}
	b = append(b, '{')
	fields := md.Fields()
	n := 0
	for i := range fields.Len() {
		fd := fields.Get(i)
		if fd.ContainingOneof() != nil && !m.Has(fd) {
			continue
		}
		if n > 0 {
			b = append(b, ',')
		}
		n++
		b = appendString(b, string(fd.Name()))
		b = append(b, ':')
		var err error
		switch {
		case fd.IsList():
			b, err = appendList(b, fd, m.Get(fd).List())
		case fd.IsMap():
			b, err = appendMap(b, fd, m.Get(fd).Map())
		case fd.Message() != nil && !m.Has(fd):
			b = append(b, "null"...)
		default:
			b, err = appendValue(b, fd, m.Get(fd))
		}
		if err != nil {
			return nil, err
		}
	}
	return append(b, '}'), nil
}

func appendList(b []byte, fd protoreflect.FieldDescriptor, l protoreflect.List) ([]byte, error) {
	b = append(b, '[')
	for i := range l.Len() {
		if i > 0 {
			b = append(b, ',')
		}
		var err error
		if b, err = appendValue(b, fd, l.Get(i)); err != nil {
			return nil, err
		}
	}
	return append(b, ']'), nil
}

func appendMap(b []byte, fd protoreflect.FieldDescriptor, mp protoreflect.Map) ([]byte, error) {
	keys := make([]protoreflect.MapKey, 0, mp.Len())
	mp.Range(func(k protoreflect.MapKey, _ protoreflect.Value) bool {
		keys = append(keys, k)
		return true
	})
	slices.SortFunc(keys, compareKeys)
	b = append(b, '{')
	for i, k := range keys {
		if i > 0 {
			b = append(b, ',')
		}
		b = appendString(b, k.String())
		b = append(b, ':')
		var err error
		if b, err = appendValue(b, fd.MapValue(), mp.Get(k)); err != nil {
			return nil, err
		}
	}
	return append(b, '}'), nil
}

// compareKeys orders the keys of a map as the JSON of Protobuf does: false
// before true, numbers by value, strings by their bytes.
func compareKeys(x, y protoreflect.MapKey) int {
	switch xv := x.Interface().(type) {
	case bool:
		yv := y.Bool()
		switch {
		case xv == yv:
			return 0
		case !xv:
			return -1
		}
		return 1
	case int32, int64:
		return cmp.Compare(x.Int(), y.Int())
	case uint32, uint64:
		return cmp.Compare(x.Uint(), y.Uint())
	}
	return cmp.Compare(x.String(), y.String())
}

func appendValue(b []byte, fd protoreflect.FieldDescriptor, v protoreflect.Value) ([]byte, error) {
	switch fd.Kind() {
	case protoreflect.BoolKind:
		return strconv.AppendBool(b, v.Bool()), nil
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return strconv.AppendInt(b, v.Int(), 10), nil
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind, protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return strconv.AppendUint(b, v.Uint(), 10), nil
	case protoreflect.FloatKind:
		return appendFloat(b, v.Float(), 32), nil
	case protoreflect.DoubleKind:
		return appendFloat(b, v.Float(), 64), nil
	case protoreflect.StringKind:
		return appendString(b, v.String()), nil
	case protoreflect.BytesKind:
		return appendString(b, base64.StdEncoding.EncodeToString(v.Bytes())), nil
	case protoreflect.EnumKind:
		if fd.Enum().FullName() == "google.protobuf.NullValue" {
			return append(b, "null"...), nil
		}
		if ev := fd.Enum().Values().ByNumber(v.Enum()); ev != nil {
			return appendString(b, string(ev.Name())), nil
		}
		return strconv.AppendInt(b, int64(v.Enum()), 10), nil
	}
	return appendMessage(b, v.Message())
}

func appendFloat(b []byte, f float64, bits int) []byte {
	switch {
	case math.IsNaN(f):
		return append(b, `"NaN"`...)
	case math.IsInf(f, 1):
		return append(b, `"Infinity"`...)
	case math.IsInf(f, -1):
		return append(b, `"-Infinity"`...)
	}
	return strconv.AppendFloat(b, f, 'g', -1, bits)
}

func appendString(b []byte, s string) []byte {
	q, _ := json.Marshal(s)
	return append(b, q...)
}

// appendWellKnown appends a message of a well-known type, which has a JSON
// form of its own, with its 64-bit integers as numbers.
func appendWellKnown(b []byte, m protoreflect.Message) ([]byte, error) {
	switch m.Descriptor().FullName() {
	case "google.protobuf.Int64Value":
		return strconv.AppendInt(b, m.Get(m.Descriptor().Fields().ByName("value")).Int(), 10), nil
	case "google.protobuf.UInt64Value":
		return strconv.AppendUint(b, m.Get(m.Descriptor().Fields().ByName("value")).Uint(), 10), nil
	}
	j, err := protojson.Marshal(m.Interface())
	if err != nil {
		return nil, err
	}
	return append(b, j...), nil
}
