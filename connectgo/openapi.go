package connectgo

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/getkin/kin-openapi/openapi2"
	"github.com/getkin/kin-openapi/openapi2conv"
	"github.com/getkin/kin-openapi/openapi3"
	"go.yaml.in/yaml/v4"
)

// An API is a REST API that an OpenAPI document describes. The programs of
// execute call its operations as they call RPCs, and search and describe
// read them.
type API struct {
	// Name begins the names of the operations in the programs, such as
	// petstore in "petstore.getPetById": letters, digits and _. Empty is the
	// title of the document in snake case.
	Name string
	// Location is where the document is: an http or https URL, a file, or
	// github://owner/repo/path[@ref] for a file of a public repository on
	// GitHub. A URL that has no document, such as https://api.example.com,
	// is looked at for one at the paths where frameworks serve theirs:
	// /openapi.json, /v3/api-docs, /swagger.json and others.
	Location string
	// Document is the document itself, in JSON or YAML, when it is not read
	// from Location, such as one that the binary embeds. Location then gives
	// the URL or the file against which its relative servers and references
	// resolve, if it has some.
	Document []byte
	// Server is the base URL of the calls, such as
	// https://staging.example.com/v1. Empty is the first server of the
	// document, with the defaults of its variables, resolved against the
	// URL of the document.
	Server string
	// Header is set on each call, such as an Authorization header with a
	// credential of the API. The requests for the document carry it only
	// when they go to the origin of Server, and a redirect to another origin
	// carries it not.
	Header http.Header
	// Client makes the calls, and reads the document and those that it
	// refers to. Nil is http.DefaultClient.
	Client *http.Client
}

// OpenAPI returns the Source of the operations of apis, from their OpenAPI
// documents, which it reads now: OpenAPI 3.0, 3.1 or 3.2, or Swagger 2.0,
// in JSON or YAML. An operation whose body the programs cannot send, such
// as multipart/form-data, is left out; describe of its API names it.
//
// A document from the network can refer to other documents of its origin,
// but not to files or to other hosts, and the requests for them follow no
// redirect out of the origin. The calls carry no header of the MCP request, whose
// credentials are for this server: give those of an API in its Header, or
// name headers of the MCP request in the Header of the Source to forward
// them, for an API that takes the credentials of this server.
func OpenAPI(ctx context.Context, apis ...API) (Source, error) {
	var src Source
	names := map[string]bool{}
	for _, a := range apis {
		r, err := loadAPI(ctx, a)
		if err != nil {
			return Source{}, err
		}
		if names[r.name] {
			return Source{}, fmt.Errorf("connectgo: two APIs are named %s: set Name", r.name)
		}
		names[r.name] = true
		src.apis = append(src.apis, r)
	}
	return src, nil
}

// maxDocument is the size of the largest document that OpenAPI reads.
const maxDocument = 64 << 20

// discoveryPaths are where frameworks serve their documents, which mcpizer
// looks at, under a URL that has no document.
var discoveryPaths = []string{
	"/openapi.json",            // FastAPI
	"/openapi.yaml",            //
	"/docs/openapi.json",       //
	"/swagger.json",            // Swagger 2.0
	"/v3/api-docs",             // springdoc
	"/v2/api-docs",             // SpringFox
	"/api-docs",                // SpringFox, Express
	"/api/openapi.json",        //
	"/api/v1/openapi.json",     //
	"/api/swagger.json",        //
	"/swagger/v1/swagger.json", // ASP.NET Core
	"/_spec",                   //
	"/spec",                    //
	"/api-spec.json",           //
}

// A docLoader reads the documents of an API.
type docLoader struct {
	ctx    context.Context
	client *http.Client
	header http.Header
	origin *url.URL // of Server: the requests to it carry header
}

func loadAPI(ctx context.Context, a API) (*restAPI, error) {
	what := cmp.Or(a.Location, cmp.Or(a.Name, "an API"))
	var server *url.URL
	if a.Server != "" {
		u, err := url.Parse(a.Server)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
			return nil, fmt.Errorf("connectgo: the server %q of %s is not an http or https URL", a.Server, what)
		}
		server = u
	}
	l := &docLoader{ctx: ctx, client: cmp.Or(a.Client, http.DefaultClient), header: a.Header, origin: server}
	data, loc, err := l.document(a)
	if err != nil {
		return nil, err
	}
	doc, err := l.parse(data, loc)
	if err != nil {
		return nil, fmt.Errorf("connectgo: the OpenAPI document %s: %w", what, err)
	}
	r, err := newRESTAPI(a, doc, loc, server, l.client)
	if err != nil {
		return nil, fmt.Errorf("connectgo: the OpenAPI document %s: %w", what, err)
	}
	return r, nil
}

// location returns the URL of a Location: that of raw.githubusercontent.com
// for a github:// path, and a URL with no scheme, the path with slashes, for
// a file.
func location(s string) (*url.URL, error) {
	if rest, ok := strings.CutPrefix(s, "github://"); ok {
		path, ref, _ := strings.Cut(rest, "@")
		parts := strings.SplitN(path, "/", 3)
		if len(parts) < 3 || slices.Contains(parts, "") {
			return nil, fmt.Errorf("connectgo: %s is not github://owner/repo/path[@ref]", s)
		}
		return url.Parse("https://raw.githubusercontent.com/" + parts[0] + "/" + parts[1] + "/" + cmp.Or(ref, "HEAD") + "/" + parts[2])
	}
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		u, err := url.Parse(s)
		if err != nil || u.Host == "" {
			return nil, fmt.Errorf("connectgo: %s is not a URL", s)
		}
		return u, nil
	}
	path := strings.TrimPrefix(s, "file://")
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("connectgo: the file %s: %w", s, err)
	}
	return &url.URL{Path: filepath.ToSlash(abs)}, nil
}

// document returns the document of a and its location.
func (l *docLoader) document(a API) ([]byte, *url.URL, error) {
	var loc *url.URL
	if a.Location != "" {
		var err error
		if loc, err = location(a.Location); err != nil {
			return nil, nil, err
		}
	}
	switch {
	case a.Document != nil:
		return a.Document, loc, nil
	case loc == nil:
		return nil, nil, errors.New("connectgo: an API has no Location and no Document")
	case loc.Scheme == "":
		data, err := os.ReadFile(filepath.FromSlash(loc.Path))
		if err != nil {
			return nil, nil, fmt.Errorf("connectgo: the OpenAPI document %s: %w", a.Location, err)
		}
		return data, loc, nil
	}
	return l.discover(loc)
}

// discover returns the document at u, or else under u, at one of the
// discoveryPaths, unless u names a file, such as openapi.yaml.
func (l *docLoader) discover(u *url.URL) ([]byte, *url.URL, error) {
	data, status, err := l.get(u, nil)
	if err != nil {
		return nil, nil, err
	}
	if status == http.StatusOK && isDocument(data) {
		return data, u, nil
	}
	first := fmt.Sprintf("%d %s", status, http.StatusText(status))
	hint := ""
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		hint = ": set Server, so that the requests to its origin carry Header, or give the document as Document"
	}
	if ext := strings.ToLower(filepath.Ext(u.Path)); ext == ".json" || ext == ".yaml" || ext == ".yml" {
		if status == http.StatusOK {
			return nil, nil, fmt.Errorf("connectgo: %s is not an OpenAPI or Swagger document", u)
		}
		return nil, nil, fmt.Errorf("connectgo: the OpenAPI document %s: %s%s", u, first, hint)
	}
	for _, p := range discoveryPaths {
		v := *u
		v.Path, v.RawPath, v.RawQuery, v.Fragment = strings.TrimSuffix(u.Path, "/")+p, "", "", ""
		data, status, err := l.get(&v, nil)
		if err != nil {
			return nil, nil, err
		}
		if status == http.StatusOK && isDocument(data) {
			return data, &v, nil
		}
	}
	return nil, nil, fmt.Errorf("connectgo: no OpenAPI document at %s, which answered %s%s, nor under it at %s or the other paths where frameworks serve theirs",
		u, first, hint, discoveryPaths[0])
}

// get returns what a GET of u answers, with its status.
// get reads u, and follows no redirect out of the origin of within, unless
// within is nil.
func (l *docLoader) get(u, within *url.URL) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(l.ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, 0, fmt.Errorf("connectgo: the OpenAPI document %s: %w", u, err)
	}
	req.Header.Set("Accept", "application/json, application/yaml;q=0.9, */*;q=0.8")
	client := l.client
	if l.origin != nil && sameOrigin(u, l.origin) {
		for k, vs := range l.header {
			for _, v := range vs {
				req.Header.Add(k, v)
			}
		}
		client = staying(client, l.origin, slices.Collect(maps.Keys(l.header)))
	}
	if within != nil {
		client = confined(client, within)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("connectgo: the OpenAPI document %s: %w", u, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDocument+1))
	if err != nil {
		return nil, 0, fmt.Errorf("connectgo: the OpenAPI document %s: %w", u, err)
	}
	if len(data) > maxDocument {
		return nil, 0, fmt.Errorf("connectgo: the OpenAPI document %s is larger than %d MiB", u, maxDocument>>20)
	}
	return data, resp.StatusCode, nil
}

// staying returns client, or a copy of it whose redirects to an origin other
// than origin carry none of the headers names, so that the credentials of an
// API go to the API alone. The client of Go keeps all but Authorization and
// cookies on a redirect to another host.
func staying(client *http.Client, origin *url.URL, names []string) *http.Client {
	if len(names) == 0 {
		return client
	}
	c := *client
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if !sameOrigin(req.URL, origin) {
			for _, k := range names {
				req.Header.Del(k)
			}
		}
		if client.CheckRedirect != nil {
			return client.CheckRedirect(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &c
}

// confined returns a copy of client that follows no redirect out of origin.
func confined(client *http.Client, origin *url.URL) *http.Client {
	c := *client
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if !sameOrigin(req.URL, origin) {
			return fmt.Errorf("it redirects to %s, of another origin, which is not read", req.URL.Redacted())
		}
		if client.CheckRedirect != nil {
			return client.CheckRedirect(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &c
}

// sameOrigin reports whether u and v have the same scheme, host and port.
func sameOrigin(u, v *url.URL) bool {
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if strings.EqualFold(u.Scheme, "https") {
			return "443"
		}
		return "80"
	}
	return strings.EqualFold(u.Scheme, v.Scheme) && strings.EqualFold(u.Hostname(), v.Hostname()) && port(u) == port(v)
}

// version returns the version of the OpenAPI or Swagger document in data.
func version(data []byte) (openapi, swagger string, err error) {
	var probe struct {
		OpenAPI any `json:"openapi" yaml:"openapi"`
		Swagger any `json:"swagger" yaml:"swagger"`
	}
	// A large document is JSON more often than not, which encoding/json
	// reads much faster than a parser of YAML.
	if trimmed := bytes.TrimSpace(data); len(trimmed) > 0 && trimmed[0] == '{' && json.Unmarshal(trimmed, &probe) == nil {
		return text(probe.OpenAPI), text(probe.Swagger), nil
	}
	if err := yaml.Unmarshal(data, &probe); err != nil {
		return "", "", err
	}
	return text(probe.OpenAPI), text(probe.Swagger), nil
}

func text(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func isDocument(data []byte) bool {
	openapi, swagger, err := version(data)
	return err == nil && (strings.HasPrefix(openapi, "3.") || swagger == "2.0")
}

// parse returns the document in data, from loc, as OpenAPI 3.
func (l *docLoader) parse(data []byte, loc *url.URL) (*openapi3.T, error) {
	openapi, swagger, err := version(data)
	if err != nil {
		return nil, fmt.Errorf("it is not JSON or YAML: %w", err)
	}
	loader := &openapi3.Loader{Context: l.ctx, IsExternalRefsAllowed: true, ReadFromURIFunc: openapi3.URIMapCache(l.readRef(loc))}
	switch {
	case strings.HasPrefix(openapi, "3."):
		if loc == nil {
			return loader.LoadFromData(data)
		}
		return loader.LoadFromDataWithPath(data, loc)
	case swagger == "2.0":
		js, err := yamlToJSON(data)
		if err != nil {
			return nil, err
		}
		var doc2 openapi2.T
		if err := json.Unmarshal(js, &doc2); err != nil {
			return nil, err
		}
		return openapi2conv.ToV3WithLoader(&doc2, loader, loc)
	}
	return nil, errors.New("it is not an OpenAPI 3 or Swagger 2.0 document")
}

// readRef returns how the loader reads the documents that one from base
// refers to, over http and https by l. A document from the network reads
// only those of its origin, so that it cannot have this process read a host
// of its choice, such as one of a private network; one that is a file reads
// the files too, by their paths. A file URL is read for none, as a document
// from the network that a file refers to could give one.
func (l *docLoader) readRef(base *url.URL) openapi3.ReadFromURIFunc {
	files := base != nil && base.Scheme == ""
	var within *url.URL
	if base != nil && (base.Scheme == "http" || base.Scheme == "https") {
		within = base
	}
	return func(_ *openapi3.Loader, u *url.URL) ([]byte, error) {
		switch u.Scheme {
		case "http", "https":
			if within != nil && !sameOrigin(u, within) {
				return nil, fmt.Errorf("a document of %s refers to %s, of another origin, which is not read: give the documents as files", within.Host, u.Redacted())
			}
			data, status, err := l.get(u, within)
			if err != nil {
				return nil, err
			}
			if status != http.StatusOK {
				return nil, fmt.Errorf("%s answered %d %s", u.Redacted(), status, http.StatusText(status))
			}
			return data, nil
		case "":
			if !files {
				return nil, fmt.Errorf("a document that is not a file refers to the file %s, which is not read", u.Path)
			}
			return os.ReadFile(filepath.FromSlash(u.Path))
		case "file":
			if !files {
				return nil, fmt.Errorf("a document that is not a file refers to the file %s, which is not read", u.Path)
			}
			return nil, fmt.Errorf("the file URL %s is not read: refer to the file by its path", u)
		}
		return nil, fmt.Errorf("%s is not http, https or a file", u.Redacted())
	}
}

// yamlToJSON returns data, in YAML or JSON, in JSON.
func yamlToJSON(data []byte) ([]byte, error) {
	if json.Valid(data) {
		return data, nil
	}
	var v any
	if err := yaml.Unmarshal(data, &v); err != nil {
		return nil, err
	}
	return json.Marshal(jsonValue(v))
}

// jsonValue returns v, decoded from YAML, with str keys for JSON.
func jsonValue(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			v[k] = jsonValue(x)
		}
		return v
	case map[any]any:
		m := make(map[string]any, len(v))
		for k, x := range v {
			m[fmt.Sprint(k)] = jsonValue(x)
		}
		return m
	case []any:
		for i, x := range v {
			v[i] = jsonValue(x)
		}
		return v
	}
	return v
}

// ReadCatalog returns the APIs of a catalog: a list of OpenAPI documents in
// YAML or JSON, as the schema_sources of a configuration of mcpizer give
// them. Each entry is the Location of a document, or a mapping of its url
// and of the name, server and headers of its API:
//
//	schema_sources:
//	  - https://petstore3.swagger.io/api/v3/openapi.json
//	  - url: github://acme/specs/billing.yaml@v2
//	    name: billing
//	    server: https://billing.acme.example
//	    headers:
//	      Authorization: Bearer ${BILLING_TOKEN}
//
// The catalog can be the list alone, too. ${NAME} in a value is the
// environment variable NAME, so that the catalog holds no secret: one that
// is not set is an error. An entry of a gRPC or Connect service, which
// mcpizer takes too, is an error: give those with Remote.
func ReadCatalog(data []byte) ([]API, error) {
	var root any
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("connectgo: the catalog: %w", err)
	}
	list := jsonValue(root)
	if m, ok := list.(map[string]any); ok {
		if list, ok = m["schema_sources"]; !ok {
			return nil, errors.New("connectgo: the catalog has no schema_sources")
		}
	}
	entries, ok := list.([]any)
	if !ok {
		return nil, errors.New("connectgo: the catalog is not a list of OpenAPI documents")
	}
	var apis []API
	for i, e := range entries {
		a, err := catalogEntry(e)
		if err != nil {
			return nil, fmt.Errorf("connectgo: the entry %d of the catalog: %w", i+1, err)
		}
		apis = append(apis, a)
	}
	return apis, nil
}

func catalogEntry(e any) (API, error) {
	fields, ok := e.(map[string]any)
	if s, isStr := e.(string); isStr {
		fields, ok = map[string]any{"url": s}, true
	}
	if !ok {
		return API{}, errors.New("it is not a URL or a mapping")
	}
	str := func(key string) (string, error) {
		v, ok := fields[key]
		if !ok || v == nil {
			return "", nil
		}
		s, ok := v.(string)
		if !ok {
			return "", fmt.Errorf("its %s is not a str", key)
		}
		return expand(s)
	}
	var a API
	var err error
	if a.Location, err = str("url"); err != nil {
		return API{}, err
	}
	if a.Location == "" {
		return API{}, errors.New("it has no url")
	}
	typ, _ := fields["type"].(string)
	if strings.HasPrefix(a.Location, "grpc://") || strings.HasSuffix(strings.ToLower(strings.TrimSuffix(strings.SplitN(a.Location, "@", 2)[0], "/")), ".proto") ||
		typ != "" && !strings.EqualFold(typ, "openapi") {
		return API{}, fmt.Errorf("%s is a gRPC or Connect service, not an OpenAPI document: give it with Remote", a.Location)
	}
	if a.Name, err = str("name"); err != nil {
		return API{}, err
	}
	if a.Server, err = str("server"); err != nil {
		return API{}, err
	}
	if h, ok := fields["headers"]; ok && h != nil {
		headers, ok := h.(map[string]any)
		if !ok {
			return API{}, errors.New("its headers are not a mapping")
		}
		a.Header = http.Header{}
		for _, k := range slices.Sorted(maps.Keys(headers)) {
			s, ok := headers[k].(string)
			if !ok {
				return API{}, fmt.Errorf("its header %s is not a str", k)
			}
			if s, err = expand(s); err != nil {
				return API{}, err
			}
			a.Header.Set(k, s)
		}
	}
	return a, nil
}

var envRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// expand returns s with the environment variable NAME for each ${NAME}.
func expand(s string) (string, error) {
	var missing string
	out := envRef.ReplaceAllStringFunc(s, func(m string) string {
		v, ok := os.LookupEnv(m[2 : len(m)-1])
		if !ok && missing == "" {
			missing = m[2 : len(m)-1]
		}
		return v
	})
	if missing != "" {
		return "", fmt.Errorf("the environment variable %s is not set", missing)
	}
	return out, nil
}

var nameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// snake returns title as a name: its words in lower case, joined by _.
func snake(title string) string {
	words := strings.FieldsFunc(title, func(r rune) bool {
		return r > unicode.MaxASCII || !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	name := strings.ToLower(strings.Join(words, "_"))
	if name != "" && name[0] >= '0' && name[0] <= '9' {
		name = "api_" + name
	}
	return name
}
