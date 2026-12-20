package connectgo

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/getkin/kin-openapi/openapi3"
)

// A restAPI is an API whose OpenAPI document OpenAPI read.
type restAPI struct {
	name, title, version, doc string
	server                    string // the base URL of the calls, for the descriptions
	header                    http.Header
	client                    *http.Client
	ops                       []*operation
	skipped                   []string                    // the operations that the programs cannot call, and why
	schemas                   map[*openapi3.Schema]string // the names of the schemas of the components
}

// An operation of a REST API, which the programs call.
type operation struct {
	api          *restAPI
	id           string // the operationId, or the method and the path
	name         string // in the programs: the name of the API, a dot and id
	method, path string
	base         *url.URL // the server of the calls
	doc          string
	deprecated   bool
	tags         []string
	params       []*param
	body         *body
	result       *openapi3.SchemaRef // the schema of the response, in JSON
	resultKind   resultKind
	accept       string // the media type of the response, for Accept
}

type resultKind int

const (
	resultAny  resultKind = iota // the document does not say
	resultJSON                   // JSON, of result
	resultText                   // text
	resultNone                   // no content
)

// A param is a parameter of an operation.
type param struct {
	key      string // in the request: the name, or name_in when two parameters have the name
	name, in string
	required bool
	style    string
	explode  bool
	json     bool // its value is JSON, as its content says
	schema   *openapi3.SchemaRef
	doc      string
}

type bodyKind int

const (
	bodyJSON bodyKind = iota
	bodyForm          // application/x-www-form-urlencoded
	bodyText          // text/plain and the other text
)

// A body is the body of the requests of an operation.
type body struct {
	key      string // in the request: body, or body_ when a parameter is named body
	kind     bodyKind
	media    string // the Content-Type of the requests
	required bool
	schema   *openapi3.SchemaRef
	doc      string
}

// methodOrder is the order of the operations of a path.
var methodOrder = []string{"GET", "PUT", "POST", "DELETE", "OPTIONS", "HEAD", "PATCH", "TRACE", "QUERY"}

func newRESTAPI(a API, doc *openapi3.T, loc, server *url.URL, client *http.Client) (*restAPI, error) {
	r := &restAPI{name: a.Name, header: a.Header.Clone(), client: client, schemas: map[*openapi3.Schema]string{}}
	if doc.Info != nil {
		r.title, r.version, r.doc = strings.TrimSpace(doc.Info.Title), strings.TrimSpace(doc.Info.Version), strings.TrimSpace(doc.Info.Description)
	}
	if r.name == "" {
		if r.name = snake(r.title); r.name == "" {
			return nil, errors.New("its title gives no name to its API: set Name")
		}
	}
	if !nameRE.MatchString(r.name) {
		return nil, fmt.Errorf("the name %q of its API is not letters, digits and _", r.name)
	}
	base := server
	if base == nil {
		var err error
		if base, err = serverURL(doc.Servers, loc); err != nil {
			return nil, err
		}
	}
	r.server = base.String()
	if doc.Components != nil {
		for name, s := range doc.Components.Schemas {
			if s != nil && s.Value != nil {
				r.schemas[s.Value] = name
			}
		}
	}
	var paths []string
	if doc.Paths != nil {
		paths = doc.Paths.Keys()
	}
	ids := map[string]int{}
	for _, path := range paths {
		if item := doc.Paths.Value(path); item != nil {
			for _, op := range item.Operations() {
				if op != nil && op.OperationID != "" {
					ids[op.OperationID]++
				}
			}
		}
	}
	for _, path := range paths {
		item := doc.Paths.Value(path)
		if item == nil {
			continue
		}
		ops := map[string]*openapi3.Operation{}
		for m, op := range item.Operations() {
			if op != nil {
				ops[strings.ToUpper(m)] = op
			}
		}
		for _, method := range methods(ops) {
			op := ops[method]
			id := op.OperationID
			if id == "" || ids[id] > 1 {
				id = method + " " + path
			}
			o, why := r.operation(id, method, path, item, op)
			if why == "" {
				o.base, why = base, ""
				if server == nil {
					o.base, why = opServer(base, loc, item, op)
				}
			}
			if why != "" {
				r.skipped = append(r.skipped, method+" "+path+": "+why)
				continue
			}
			r.ops = append(r.ops, o)
		}
	}
	if len(r.ops) == 0 {
		return nil, errors.New("it has no operation that the programs can call")
	}
	return r, nil
}

// methods returns the methods of ops in methodOrder, then the others.
func methods(ops map[string]*openapi3.Operation) []string {
	var out []string
	for _, m := range methodOrder {
		if ops[m] != nil {
			out = append(out, m)
		}
	}
	for _, m := range slices.Sorted(maps.Keys(ops)) {
		if !slices.Contains(methodOrder, m) {
			out = append(out, m)
		}
	}
	return out
}

// serverURL returns the first of servers, with the defaults of its
// variables, resolved against loc, the location of the document; "/" when
// there is none, as OpenAPI has it.
func serverURL(servers openapi3.Servers, loc *url.URL) (*url.URL, error) {
	raw := "/"
	if len(servers) > 0 && servers[0] != nil {
		raw = servers[0].URL
		for name, v := range servers[0].Variables {
			if v != nil {
				raw = strings.ReplaceAll(raw, "{"+name+"}", v.Default)
			}
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("its server %q: %w", raw, err)
	}
	if !u.IsAbs() {
		if loc == nil || loc.Scheme == "" {
			return nil, fmt.Errorf("its server %q is relative to its URL, which it has not: set Server", raw)
		}
		u = loc.ResolveReference(u)
	}
	if u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("its server %s is not an http or https URL: set Server", u)
	}
	return u, nil
}

// opServer returns the server of an operation: its own, that of its path,
// or base, that of the document.
func opServer(base, loc *url.URL, item *openapi3.PathItem, op *openapi3.Operation) (*url.URL, string) {
	for _, ss := range []openapi3.Servers{deref(op.Servers), item.Servers} {
		if len(ss) > 0 {
			u, err := serverURL(ss, loc)
			if err != nil {
				return nil, err.Error()
			}
			return u, ""
		}
	}
	return base, ""
}

func deref[T any](p *T) (v T) {
	if p != nil {
		v = *p
	}
	return v
}

var pathVar = regexp.MustCompile(`\{([^{}]+)\}`)

// operation returns the operation of method on path, or why the programs
// cannot call it.
func (r *restAPI) operation(id, method, path string, item *openapi3.PathItem, op *openapi3.Operation) (*operation, string) {
	o := &operation{api: r, id: id, name: r.name + "." + id, method: method, path: path, deprecated: op.Deprecated, tags: op.Tags}
	o.doc = joinDoc(cmp.Or(op.Summary, item.Summary), cmp.Or(op.Description, item.Description))
	type key struct{ name, in string }
	var ps []*openapi3.Parameter
	at := map[key]int{}
	for _, list := range []openapi3.Parameters{item.Parameters, op.Parameters} {
		for _, ref := range list {
			if ref == nil || ref.Value == nil {
				continue
			}
			k := key{ref.Value.Name, ref.Value.In}
			if i, ok := at[k]; ok {
				ps[i] = ref.Value
				continue
			}
			at[k] = len(ps)
			ps = append(ps, ref.Value)
		}
	}
	count := map[string]int{}
	for _, p := range ps {
		count[p.Name]++
	}
	for _, p := range ps {
		switch p.In {
		case openapi3.ParameterInPath, openapi3.ParameterInQuery, openapi3.ParameterInCookie:
		case openapi3.ParameterInHeader:
			if n := http.CanonicalHeaderKey(p.Name); n == "Accept" || n == "Content-Type" || n == "Authorization" {
				continue // OpenAPI ignores them
			}
		default:
			if p.Required {
				return nil, fmt.Sprintf("its parameter %s is in %s, where the programs cannot give it", p.Name, p.In)
			}
			continue
		}
		q := &param{key: p.Name, name: p.Name, in: p.In, required: p.Required || p.In == openapi3.ParameterInPath, schema: p.Schema, doc: strings.TrimSpace(p.Description)}
		if count[p.Name] > 1 {
			q.key = p.Name + "_" + p.In
		}
		if q.schema == nil {
			for _, m := range slices.Sorted(maps.Keys(p.Content)) {
				if p.Content[m] != nil {
					q.schema, q.json = p.Content[m].Schema, true
					break
				}
			}
		}
		q.style = p.Style
		if q.style == "" {
			q.style = "simple"
			if p.In == openapi3.ParameterInQuery || p.In == openapi3.ParameterInCookie {
				q.style = "form"
			}
		}
		q.explode = q.style == "form"
		if p.Explode != nil {
			q.explode = *p.Explode
		}
		o.params = append(o.params, q)
	}
	for _, m := range pathVar.FindAllStringSubmatch(path, -1) {
		if !slices.ContainsFunc(o.params, func(p *param) bool { return p.in == openapi3.ParameterInPath && p.name == m[1] }) {
			return nil, "its path has {" + m[1] + "}, which no parameter gives"
		}
	}
	if op.RequestBody != nil && op.RequestBody.Value != nil && len(op.RequestBody.Value.Content) > 0 {
		rb := op.RequestBody.Value
		kind, media, mt := bodyMedia(rb.Content)
		switch {
		case mt != nil:
			b := &body{key: "body", kind: kind, media: media, required: rb.Required, schema: mt.Schema, doc: strings.TrimSpace(rb.Description)}
			for slices.ContainsFunc(o.params, func(p *param) bool { return p.key == b.key }) {
				b.key += "_"
			}
			o.body = b
		case rb.Required:
			return nil, "its body is " + strings.Join(slices.Sorted(maps.Keys(rb.Content)), " or ") + ", which the programs cannot send"
		}
	}
	o.result, o.resultKind, o.accept = responseOf(op.Responses)
	return o, ""
}

// joinDoc returns the summary and the description of an operation.
func joinDoc(summary, description string) string {
	summary, description = strings.TrimSpace(summary), strings.TrimSpace(description)
	if summary == "" || strings.HasPrefix(description, summary) {
		return description
	}
	if description == "" {
		return summary
	}
	return summary + "\n\n" + description
}

func baseMedia(m string) string {
	m, _, _ = strings.Cut(m, ";")
	return strings.ToLower(strings.TrimSpace(m))
}

func isJSONMedia(m string) bool {
	m = baseMedia(m)
	return m == "application/json" || strings.HasSuffix(m, "+json") || m == "*/*"
}

func isTextMedia(m string) bool {
	m = baseMedia(m)
	return strings.HasPrefix(m, "text/") || m == "application/xml" || strings.HasSuffix(m, "+xml") ||
		m == "application/yaml" || m == "application/x-yaml" || m == "application/javascript"
}

// bodyMedia returns the media type of content that the programs send: JSON,
// a form, or text.
func bodyMedia(content openapi3.Content) (bodyKind, string, *openapi3.MediaType) {
	keys := slices.Sorted(maps.Keys(content))
	for _, k := range keys {
		if isJSONMedia(k) && content[k] != nil {
			if strings.Contains(k, "*") {
				return bodyJSON, "application/json", content[k]
			}
			return bodyJSON, k, content[k]
		}
	}
	for _, k := range keys {
		if baseMedia(k) == "application/x-www-form-urlencoded" && content[k] != nil {
			return bodyForm, k, content[k]
		}
	}
	for _, k := range keys {
		if strings.HasPrefix(baseMedia(k), "text/") && content[k] != nil {
			if strings.Contains(k, "*") {
				return bodyText, "text/plain; charset=utf-8", content[k]
			}
			return bodyText, k, content[k]
		}
	}
	return 0, "", nil
}

// responseOf returns the schema of the response of an operation in JSON,
// what it is, and its media type: that of the first 2XX response, or else
// of the default one.
func responseOf(rs *openapi3.Responses) (*openapi3.SchemaRef, resultKind, string) {
	if rs == nil {
		return nil, resultAny, ""
	}
	code := ""
	for _, k := range rs.Keys() {
		if len(k) == 3 && k[0] == '2' && k[1] >= '0' && k[1] <= '9' {
			code = k
			break
		}
	}
	if code == "" && rs.Value("2XX") != nil {
		code = "2XX"
	}
	if code == "" && rs.Default() != nil {
		code = "default"
	}
	ref := rs.Value(code)
	switch {
	case code == "204" || code == "205":
		return nil, resultNone, ""
	case ref == nil || ref.Value == nil || len(ref.Value.Content) == 0:
		return nil, resultAny, ""
	}
	content := ref.Value.Content
	keys := slices.Sorted(maps.Keys(content))
	accept := func(k string) string {
		if strings.Contains(k, "*") {
			return ""
		}
		return k
	}
	for _, k := range keys {
		if isJSONMedia(k) && content[k] != nil {
			return content[k].Schema, resultJSON, accept(k)
		}
	}
	for _, k := range keys {
		if isTextMedia(k) {
			return nil, resultText, accept(k)
		}
	}
	return nil, resultText, accept(keys[0])
}

// fields returns the request of o in, the request dict of the program
// merged with the keywords, after checking it against the parameters.
func (o *operation) fields(in map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	fields := map[string]json.RawMessage{}
	if raw, ok := in["request"]; ok && string(raw) != "null" {
		if json.Unmarshal(raw, &fields) != nil {
			return nil, fmt.Errorf("the request of %s is a dict of its parameters", o.name)
		}
	}
	delete(in, "request")
	for k, v := range in {
		if _, ok := fields[k]; ok {
			return nil, fmt.Errorf("the field %s is in the request and a keyword", k)
		}
		fields[k] = v
	}
	for _, k := range slices.Sorted(maps.Keys(fields)) {
		if !slices.ContainsFunc(o.params, func(p *param) bool { return p.key == k }) && (o.body == nil || o.body.key != k) {
			return nil, fmt.Errorf("the request of %s has no %s: see describe(%q)", o.name, k, o.name)
		}
	}
	given := func(k string) bool { raw, ok := fields[k]; return ok && string(raw) != "null" }
	for _, p := range o.params {
		if p.required && !given(p.key) {
			return nil, fmt.Errorf("the request of %s needs %s: see describe(%q)", o.name, p.key, o.name)
		}
	}
	if o.body != nil && o.body.required && !given(o.body.key) {
		return nil, fmt.Errorf("the request of %s needs %s: see describe(%q)", o.name, o.body.key, o.name)
	}
	return fields, nil
}

// request returns the HTTP request of o for the fields of a program.
func (o *operation) request(ctx context.Context, fields map[string]json.RawMessage) (*http.Request, error) {
	path := o.path
	query := url.Values{}
	header := http.Header{}
	var cookies []string
	for _, p := range o.params {
		raw, ok := fields[p.key]
		if !ok || string(raw) == "null" {
			continue
		}
		v, err := decodeValue(raw)
		if err != nil {
			return nil, err
		}
		fail := func(err error) error { return fmt.Errorf("the parameter %s of %s: %w", p.key, o.name, err) }
		switch p.in {
		case openapi3.ParameterInPath:
			text, err := p.text(v, true)
			if err != nil {
				return nil, fail(err)
			}
			if text == "" || text == "." || text == ".." {
				return nil, fail(fmt.Errorf("%q is not a segment of a path", text))
			}
			path = strings.ReplaceAll(path, "{"+p.name+"}", text)
		case openapi3.ParameterInQuery:
			if err := p.addQuery(query, v); err != nil {
				return nil, fail(err)
			}
		case openapi3.ParameterInHeader:
			text, err := p.text(v, false)
			if err != nil {
				return nil, fail(err)
			}
			header.Set(p.name, text)
		case openapi3.ParameterInCookie:
			// Escaped as in a path, so that a value has no ; or space
			// that would end its cookie.
			text, err := p.text(v, true)
			if err != nil {
				return nil, fail(err)
			}
			cookies = append(cookies, p.name+"="+text)
		}
	}
	u := *o.base
	escaped := strings.TrimSuffix(o.base.EscapedPath(), "/") + path
	var err error
	if u.Path, err = url.PathUnescape(escaped); err != nil {
		return nil, err
	}
	u.RawPath = escaped
	if len(query) > 0 {
		q := u.Query()
		for _, k := range slices.Sorted(maps.Keys(query)) {
			for _, v := range query[k] {
				q.Add(k, v)
			}
		}
		u.RawQuery = q.Encode()
	}
	var content io.Reader
	contentType := ""
	if o.body != nil {
		if raw, ok := fields[o.body.key]; ok && string(raw) != "null" {
			b, err := o.body.encode(raw)
			if err != nil {
				return nil, fmt.Errorf("the body of %s: %w", o.name, err)
			}
			content, contentType = bytes.NewReader(b), o.body.media
		}
	}
	req, err := http.NewRequestWithContext(ctx, o.method, u.String(), content)
	if err != nil {
		return nil, err
	}
	for k, vs := range header {
		req.Header[k] = vs
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if o.accept != "" {
		req.Header.Set("Accept", o.accept)
	}
	if len(cookies) > 0 {
		req.Header.Set("Cookie", strings.Join(cookies, "; "))
	}
	return req, nil
}

// decodeValue returns the value in raw, with numbers as they are written.
func decodeValue(raw json.RawMessage) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	err := d.Decode(&v)
	return v, err
}

// scalar returns the text of a str, a number or a bool, in a parameter.
func scalar(v any) (string, error) {
	switch v := v.(type) {
	case string:
		return v, nil
	case json.Number:
		return v.String(), nil
	case bool:
		if v {
			return "true", nil
		}
		return "false", nil
	case nil:
		return "", nil
	}
	return "", errors.New("it is not a str, a number, a bool, or a list or a dict of them")
}

// parts returns the texts of v, a str, a number, a bool, or a list or a
// dict of them: the values of a list, and the keys and values of a dict.
func parts(v any, esc func(string) string) (items, keys []string, isMap bool, err error) {
	switch v := v.(type) {
	case []any:
		for _, x := range v {
			s, err := scalar(x)
			if err != nil {
				return nil, nil, false, err
			}
			items = append(items, esc(s))
		}
		return items, nil, false, nil
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(v)) {
			s, err := scalar(v[k])
			if err != nil {
				return nil, nil, false, err
			}
			keys, items = append(keys, esc(k)), append(items, esc(s))
		}
		return items, keys, true, nil
	}
	s, err := scalar(v)
	return []string{esc(s)}, nil, false, err
}

// text returns v as p is in the path, a header or a cookie, by the style of
// p: simple, label or matrix.
func (p *param) text(v any, path bool) (string, error) {
	esc := func(s string) string { return s }
	if path {
		esc = url.PathEscape
	}
	if p.json {
		b, err := json.Marshal(v)
		return esc(string(b)), err
	}
	items, keys, isMap, err := parts(v, esc)
	if err != nil {
		return "", err
	}
	pairs := func(kv, sep string) string {
		var out []string
		for i, k := range keys {
			if kv == "" {
				out = append(out, k, items[i])
			} else {
				out = append(out, k+kv+items[i])
			}
		}
		return strings.Join(out, sep)
	}
	_, isList := v.([]any)
	switch p.style {
	case "label":
		switch {
		case isMap && p.explode:
			return "." + pairs("=", "."), nil
		case isMap:
			return "." + pairs("", ","), nil
		case p.explode:
			return "." + strings.Join(items, "."), nil
		}
		return "." + strings.Join(items, ","), nil
	case "matrix":
		switch {
		case isMap && p.explode:
			return ";" + pairs("=", ";"), nil
		case isMap:
			return ";" + p.name + "=" + pairs("", ","), nil
		case isList && p.explode:
			return ";" + p.name + "=" + strings.Join(items, ";"+p.name+"="), nil
		}
		return ";" + p.name + "=" + strings.Join(items, ","), nil
	}
	switch {
	case isMap && p.explode:
		return pairs("=", ","), nil
	case isMap:
		return pairs("", ","), nil
	}
	return strings.Join(items, ","), nil
}

// addQuery adds v to the query as p is in it, by the style of p: form,
// spaceDelimited, pipeDelimited or deepObject.
func (p *param) addQuery(q url.Values, v any) error {
	if p.json {
		b, err := json.Marshal(v)
		q.Add(p.name, string(b))
		return err
	}
	items, keys, isMap, err := parts(v, func(s string) string { return s })
	if err != nil {
		return err
	}
	_, isList := v.([]any)
	switch {
	case isMap && p.style == "deepObject":
		for i, k := range keys {
			q.Add(p.name+"["+k+"]", items[i])
		}
	case isMap && p.explode:
		for i, k := range keys {
			q.Add(k, items[i])
		}
	case isMap:
		var out []string
		for i, k := range keys {
			out = append(out, k, items[i])
		}
		q.Add(p.name, strings.Join(out, ","))
	case isList && p.explode:
		for _, s := range items {
			q.Add(p.name, s)
		}
	case isList && p.style == "spaceDelimited":
		q.Add(p.name, strings.Join(items, " "))
	case isList && p.style == "pipeDelimited":
		q.Add(p.name, strings.Join(items, "|"))
	default:
		q.Add(p.name, strings.Join(items, ","))
	}
	return nil
}

// encode returns the body of a request for the value that a program gave.
func (b *body) encode(raw json.RawMessage) ([]byte, error) {
	switch b.kind {
	case bodyForm:
		v, err := decodeValue(raw)
		if err != nil {
			return nil, err
		}
		m, ok := v.(map[string]any)
		if !ok {
			return nil, errors.New("it is a dict, which is sent as a form")
		}
		form := url.Values{}
		for _, k := range slices.Sorted(maps.Keys(m)) {
			values := []any{m[k]}
			if list, ok := m[k].([]any); ok {
				values = list
			}
			for _, x := range values {
				if x == nil {
					continue
				}
				s, err := scalar(x)
				if err != nil {
					j, _ := json.Marshal(x)
					s = string(j)
				}
				form.Add(k, s)
			}
		}
		return []byte(form.Encode()), nil
	case bodyText:
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil, errors.New("it is a str")
		}
		return []byte(s), nil
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return nil, err
	}
	return compact.Bytes(), nil
}

// callOperation calls o with the request of a program, and returns the
// content of the response for the program.
func (a *api) callOperation(ctx context.Context, o *operation, in map[string]json.RawMessage) (string, error) {
	fields, err := o.fields(in)
	if err != nil {
		return "", err
	}
	req, err := o.request(ctx, fields)
	if err != nil {
		return "", err
	}
	var names []string
	if r, ok := ctx.Value(runKey{}).(*run); ok {
		for _, k := range a.cat.forward[o.api] {
			if vs := r.header.Values(k); len(vs) > 0 {
				req.Header[http.CanonicalHeaderKey(k)] = slices.Clone(vs)
				names = append(names, k)
			}
		}
	}
	for k, vs := range o.api.header {
		req.Header[http.CanonicalHeaderKey(k)] = slices.Clone(vs)
		names = append(names, k)
	}
	resp, err := staying(o.api.client, o.base, names).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var reader io.Reader = resp.Body
	if a.maxBody >= 0 {
		reader = io.LimitReader(resp.Body, a.maxBody+1)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return "", fmt.Errorf("the response of %s: %w", o.name, err)
	}
	if a.maxBody >= 0 && int64(len(data)) > a.maxBody {
		return "", fmt.Errorf("the response of %s is larger than %d bytes, the limit of the results", o.name, a.maxBody)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", httpError(resp.StatusCode, data)
	}
	return content(resp.Header.Get("Content-Type"), data), nil
}

// maxErrorBody is the number of bytes of the body of a failed response that
// its error has.
const maxErrorBody = 4 << 10

// httpError returns the error of a response whose status is not 2XX: the
// status, then the body.
func httpError(status int, data []byte) error {
	msg := fmt.Sprintf("HTTP %d %s", status, http.StatusText(status))
	text := strings.TrimSpace(string(data))
	switch {
	case text == "":
		return errors.New(msg)
	case !utf8.ValidString(text):
		return fmt.Errorf("%s: %d bytes", msg, len(data))
	case len(text) > maxErrorBody:
		text = strings.ToValidUTF8(text[:maxErrorBody], "") + "..."
	}
	return errors.New(msg + ": " + text)
}

// content returns the content of a response as the result of a call: its
// JSON, its text as a str, or else its bytes in base64; null when it has
// none.
func content(contentType string, data []byte) string {
	if len(bytes.TrimSpace(data)) == 0 {
		return "null"
	}
	media, _, _ := mime.ParseMediaType(contentType)
	if (isJSONMedia(media) || media == "") && json.Valid(data) {
		return string(bytes.TrimSpace(data))
	}
	text := string(data)
	if !utf8.Valid(data) {
		text = base64.StdEncoding.EncodeToString(data)
	}
	b, _ := json.Marshal(text)
	return string(b)
}
