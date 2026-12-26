// Package connectgo gives connect-go v2 services server-side Code Mode: an
// MCP server with two tools, search and execute. A program of search reads
// the API; a program of execute calls its RPCs, and only what the program
// returns goes back to the model. The programs are Python, which orochi, a
// Python 3.15 interpreter in pure Go, runs under its sandbox.
//
//	server := connect.NewServer(interceptors...)
//	ordersv1connect.RegisterOrderServiceHandler(server, shop)
//
//	mux := http.NewServeMux()
//	connecthttp.Mount(mux, server) // Connect, gRPC and gRPC-Web, as before
//	mcpHandler, err := connectgo.NewHandler(connectgo.Config{
//		ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS},
//	}, connectgo.Server(server))
//	if err != nil {
//		log.Fatal(err)
//	}
//	mux.Handle("/mcp", mcpHandler) // Code Mode
//
// The API is that of the sources. The RPCs of Server run in this process,
// through the interceptors of the server; those of Remote are services that
// others serve, called by Connect, gRPC or gRPC-Web; those of OpenAPI are
// the operations of REST APIs, from their OpenAPI documents, which a catalog
// can list (see ReadCatalog). The functions of ExecOptions.Tools are in the
// API too: Go functions, or the tools of other MCP servers (see MCPTools).
// The programs see the unary and server-streaming RPCs whose Schema is a
// Protobuf method, as generated code registers them.
//
// A program calls an RPC with api.call, with the request as a dict, and gets
// the response as a dict, in the JSON form of Protobuf with the names of the
// .proto and 64-bit integers as ints. It calls an operation of a REST API
// the same way, by its name, such as "petstore.getPetById", with its
// parameters and its body in the request, and gets the JSON of the
// response. Each call carries the headers of the MCP request that its Source
// names: Authorization for Server, so that the interceptors of the server
// check the caller as for any other call, and none for Remote and OpenAPI.
//
// Each MCP session has two Python sessions of its own, one for search and
// one for execute, so that the names that a program defines stay for the
// next programs of the same tool and session. A program of search has no
// api.call, and so cannot call the API, as its annotations tell the client.
//
// The package is not named connect, so that a program imports it beside
// connectrpc.com/connect/v2.
//
// Its guide is at https://i2y.github.io/orochi-codemode/server/connect/.
package connectgo

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/i2y/orochi"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/reflect/protoregistry"

	codemode "github.com/i2y/orochi-codemode"
)

// The names of the tools of the MCP server.
const (
	SearchTool  = "search"
	ExecuteTool = "execute"
)

// DefaultModule is the module of the API in the programs when
// ExecOptions.ToolModule is empty.
const DefaultModule = "api"

// DefaultSessionTimeout is the time after which the handler of NewHandler
// closes an MCP session that receives no request, and its Python sessions.
const DefaultSessionTimeout = 30 * time.Minute

// Config configures Code Mode.
type Config struct {
	// ExecOptions are those of the Python sessions: the sandbox, limits,
	// standard library and backend of the programs. ToolModule is
	// DefaultModule when it is empty. Tools are functions of the API, which
	// the programs of execute call beside the RPCs; search finds them, but
	// its programs have only the functions that read the API.
	ExecOptions orochi.ExecOptions
	// Files has descriptors with their comments, such as those of an image
	// that buf build writes (see FilesFromSet), to describe the RPCs,
	// messages, fields and enums to the model. The descriptors of generated
	// code have no comments.
	Files *protoregistry.Files
	// MaxMessages is the number of messages of a server stream above which a
	// call that has no limit fails. Zero is DefaultMaxMessages.
	MaxMessages int
	// Implementation names the MCP server. Nil is "connect-codemode".
	Implementation *mcp.Implementation
	// SessionTimeout is the time after which the handler of NewHandler
	// closes an MCP session that receives no request. Zero is
	// DefaultSessionTimeout; a negative value is none.
	SessionTimeout time.Duration
}

// NewServer returns the MCP server whose tools, search and execute, run
// Python programs that read and call the RPCs of the sources and the
// functions of cfg.ExecOptions.Tools.
func NewServer(cfg Config, sources ...Source) (*mcp.Server, error) {
	h, err := newHandler(cfg, sources)
	if err != nil {
		return nil, err
	}
	// The world of execute is closed when it reaches only the RPCs of this
	// process.
	h.closedWorld = len(cfg.ExecOptions.Tools) == 0 && !slices.ContainsFunc(sources, func(s Source) bool { return !s.local })
	return h.server(cfg.Implementation), nil
}

// server returns the MCP server of h.
func (h *handler) server(impl *mcp.Implementation) *mcp.Server {
	if impl == nil {
		impl = &mcp.Implementation{Name: "connect-codemode"}
	}
	s := mcp.NewServer(impl, &mcp.ServerOptions{
		Instructions: "Find the " + h.kinds + " of the API and their fields with " + SearchTool + ", then call them with " + ExecuteTool + ", in a program that does the work and returns only the answer.",
	})
	closed := false
	s.AddTool(&mcp.Tool{
		Name:        SearchTool,
		Description: h.searchDescription,
		InputSchema: json.RawMessage(codemode.InputSchema),
		Annotations: &mcp.ToolAnnotations{Title: "Search the API", ReadOnlyHint: true, OpenWorldHint: &closed},
	}, h.tool(true))
	execute := &mcp.ToolAnnotations{Title: "Call the API"}
	if h.closedWorld {
		execute.OpenWorldHint = &closed
	}
	s.AddTool(&mcp.Tool{
		Name:        ExecuteTool,
		Description: h.executeDescription,
		InputSchema: json.RawMessage(codemode.InputSchema),
		Annotations: execute,
	}, h.tool(false))
	return s
}

// NewHandler returns the handler of the MCP server of NewServer over
// streamable HTTP. Mount it on the path of the MCP endpoint, such as /mcp.
func NewHandler(cfg Config, sources ...Source) (http.Handler, error) {
	s, err := NewServer(cfg, sources...)
	if err != nil {
		return nil, err
	}
	timeout := cfg.SessionTimeout
	switch {
	case timeout == 0:
		timeout = DefaultSessionTimeout
	case timeout < 0:
		timeout = 0
	}
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s },
		&mcp.StreamableHTTPOptions{SessionTimeout: timeout}), nil
}

// handler runs the programs of the tools, in the Python sessions of each
// MCP session.
type handler struct {
	search, execute    orochi.ExecOptions
	closedWorld        bool // execute reaches only the RPCs of this process
	searchDescription  string
	executeDescription string
	kinds              string // what the programs call, such as "RPCs and operations"

	mu       sync.Mutex
	sessions map[*mcp.ServerSession]*pair

	closed func(*codemode.Session) // sees each Python session that closes, in tests
}

// A pair is the Python sessions of an MCP session.
type pair struct {
	search, execute *session
}

// A session is a Python session whose programs find the module of the API
// imported: models forget to import it.
type session struct {
	*codemode.Session
	module   string
	imported atomic.Bool // in the interpreter that the session has now
}

// run runs code, as Run does, after the import when the interpreter is new:
// at the first program, and at the first after one with which the session
// was lost. Only then, as a program may give the name another value.
func (s *session) run(ctx context.Context, code string) (string, error) {
	if !s.imported.Load() {
		text, err := s.Run(ctx, "import "+s.module)
		if err != nil {
			return "", err
		}
		s.imported.Store(outcome(text).Stop == orochi.StopFinished)
	}
	text, err := s.Run(ctx, code)
	if err == nil && outcome(text).SessionLost {
		s.imported.Store(false)
	}
	return text, err
}

func newHandler(cfg Config, sources []Source) (*handler, error) {
	module := cmp.Or(cfg.ExecOptions.ToolModule, DefaultModule)
	cat, err := newCatalog(sources, cfg.ExecOptions.Tools, cfg.Files, module)
	if err != nil {
		return nil, err
	}
	a := &api{cat: cat, max: cmp.Or(cfg.MaxMessages, DefaultMaxMessages), maxBody: cmp.Or(cfg.ExecOptions.Limits.MaxResultSize, orochi.DefaultMaxResultSize)}
	h := &handler{search: cfg.ExecOptions, execute: cfg.ExecOptions, sessions: map[*mcp.ServerSession]*pair{}, kinds: cat.kinds()}
	h.search.ToolModule, h.execute.ToolModule = module, module
	h.search.Tools = a.readTools()
	h.execute.Tools = slices.Concat(cfg.ExecOptions.Tools, a.readTools(), []orochi.Tool{a.callTool()})
	// NewSession checks the tools, such as for a name that two of them have.
	for _, opts := range []orochi.ExecOptions{h.search, h.execute} {
		s, err := codemode.NewSession(opts)
		if err != nil {
			return nil, fmt.Errorf("connectgo: %w", err)
		}
		s.Close()
	}
	h.searchDescription, h.executeDescription = describeTools(module, cat)
	return h, nil
}

// tool returns the handler of search or of execute.
func (h *handler) tool(search bool) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		code, err := codemode.Code(string(req.Params.Arguments))
		if err != nil {
			return result(err.Error(), true), nil
		}
		s, release, err := h.session(req.Session, search)
		if err != nil {
			return nil, err
		}
		defer release()
		if !search {
			r := &run{}
			if req.Extra != nil {
				r.header = req.Extra.Header.Clone()
			}
			ctx = context.WithValue(ctx, runKey{}, r)
		}
		text, err := s.run(ctx, code)
		if err != nil {
			return nil, err
		}
		return result(text, outcome(text).Stop != orochi.StopFinished), nil
	}
}

// session returns the Python session of the tool in the MCP session ss, and
// what to call when the program has run. The Python sessions of an MCP
// session close with it.
func (h *handler) session(ss *mcp.ServerSession, search bool) (*session, func(), error) {
	opts := h.execute
	if search {
		opts = h.search
	}
	if ss == nil {
		s, err := newSession(opts)
		if err != nil {
			return nil, nil, err
		}
		return s, func() { h.close(s) }, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	p, ok := h.sessions[ss]
	if !ok {
		p = &pair{}
		h.sessions[ss] = p
		go func() {
			ss.Wait()
			h.mu.Lock()
			delete(h.sessions, ss)
			sessions := []*session{p.search, p.execute}
			h.mu.Unlock()
			for _, s := range sessions {
				if s != nil {
					h.close(s)
				}
			}
		}()
	}
	s := &p.execute
	if search {
		s = &p.search
	}
	if *s == nil {
		var err error
		if *s, err = newSession(opts); err != nil {
			return nil, nil, err
		}
	}
	return *s, func() {}, nil
}

func newSession(opts orochi.ExecOptions) (*session, error) {
	s, err := codemode.NewSession(opts)
	if err != nil {
		return nil, err
	}
	return &session{Session: s, module: opts.ToolModule}, nil
}

func (h *handler) close(s *session) {
	s.Close()
	if h.closed != nil {
		h.closed(s.Session)
	}
}

// result returns the result of a tool, with text as its content.
func result(text string, isError bool) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}, IsError: isError}
}

// outcome returns how the program of the Result in text ended: its Stop and
// its SessionLost.
func outcome(text string) (res struct {
	Stop        orochi.StopReason `json:"stop"`
	SessionLost bool              `json:"session_lost"`
}) {
	json.Unmarshal([]byte(text), &res)
	return res
}

// kinds returns what the programs call: RPCs, operations, both, or
// functions.
func (c *catalog) kinds() string {
	switch {
	case c.count > 0 && len(c.apis) > 0:
		return "RPCs and operations"
	case len(c.apis) > 0:
		return "operations"
	case c.count == 0:
		return "functions"
	}
	return "RPCs"
}

// describeTools returns the descriptions of search and execute; that of
// search has the services and RPCs of the API, and its REST APIs and their
// operations, or only the services and REST APIs when the others are many.
func describeTools(module string, cat *catalog) (search, execute string) {
	r := strings.NewReplacer("api.", module+".", "module api", "module "+module)
	rest := len(cat.apis) > 0
	hits := fmt.Sprintf(`, the first paragraph of the description. The best matches come first, at most %d of them: limit=n returns n, and limit=None all. The first one has "describe" too, the text that api.describe returns for it, unless that is very long.`, searchLimit)
	var b strings.Builder
	b.WriteString(`Runs a Python 3.15 program that reads the API of this server, and returns what it prints and the value of its last expression. The program reads the API with the module api, which is imported already; it cannot call the API: call it with execute.

`)
	if rest {
		b.WriteString(`- api.search("order cancel") returns the RPCs, operations and functions whose name, description or request fields have every word, as dicts of "name" (the procedure of an RPC, or the name of an operation or a function) and "doc"` + hits + `
- For another hit, or when the first one has no "describe", print(api.describe("/package.Service/Method")) prints an RPC in Python: how to call it, and the messages and enums of its request and response as TypedDicts and Literals; the types deep in a large response are only named. describe takes the names of these, the full name of a service, a message or an enum, the name of an operation, such as "petstore.getPetById", of a REST API, of a type of one, or of a function, too.
- api.spec() returns the whole API as a dict: "services", each with its "methods", "messages" and "enums" by their full names, "apis", each with its "operations", "schemas" by their names, and "functions".
`)
	} else {
		b.WriteString(`- api.search("order cancel") returns the RPCs and functions whose name, description or request fields have every word, as dicts of "name" (the procedure of an RPC, or the name of a function) and "doc"` + hits + `
- For another hit, or when the first one has no "describe", print(api.describe("/package.Service/Method")) prints an RPC in Python: how to call it, and the messages and enums of its request and response as TypedDicts and Literals; the types deep in a large response are only named. describe takes the names of these, the full name of a service, a message or an enum, or the name of a function, too.
- api.spec() returns the whole API as a dict: "services", each with its "methods", "messages" and "enums" by their full names, and "functions".
`)
	}
	b.WriteString("- The names that a program defines stay for the next programs of this tool.\n")
	search = r.Replace(b.String()) + "\n" + cat.overview()
	b.Reset()
	b.WriteString(`Runs a Python 3.15 program that calls the API of this server with the module api, which is imported already, and returns what it prints and the value of its last expression. Only that comes back to you, so do the loops, filters, joins and sums in the program, and return the answer, not the raw data.

`)
	if cat.count > 0 || !rest {
		b.WriteString(`- Call an RPC with api.call(procedure, request), such as api.call("/package.Service/Method", {"field": value}), or with the fields as keywords. It returns the response as a dict of every field; a server-streaming RPC returns a list of its responses, until the stream ends or, with limit=n, the first n. 64-bit integers are ints, enums the names of their values, timestamps strs in RFC 3339.
- A call that fails raises api.ToolError, whose message starts with the code of the error, such as "not_found: ...".
`)
	}
	if rest {
		b.WriteString(`- Call an operation of a REST API with api.call(name, request) too, such as api.call("petstore.getPetById", {"petId": 1}), or with the parameters as keywords: the request has the parameters of the operation by their names, and its body as "body". It returns the JSON of the response, or its text as a str, and None when there is none.
- A call of an operation that fails raises api.ToolError, whose message starts with the HTTP status, such as "HTTP 404 Not Found: ...", and goes on with the body of the response.
`)
	}
	b.WriteString(`- Find the ` + cat.kinds() + ` and their fields with search first; api.search, api.describe and api.spec work here too.
- The names that a program defines stay for the next programs of this tool.
- The standard library is there; NumPy and pandas are not.
`)
	execute = r.Replace(b.String())
	if len(cat.functions) > 0 {
		execute += r.Replace(`- The API has functions too, which a program calls as api.NAME(...): search finds them, and describe gives their parameters.
`)
	}
	return search, execute
}
