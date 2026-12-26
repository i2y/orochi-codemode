package connectgo

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/i2y/orochi"
)

// helpdesk serves the REST API of testdata/helpdesk.yaml, and its documents.
type helpdesk struct {
	mu     sync.Mutex
	seen   []string      // the method, the path and the query of each call
	header []http.Header // of each call
}

type ticket struct {
	ID     int64    `json:"id"`
	Title  string   `json:"title"`
	Status string   `json:"status"`
	Tags   []string `json:"tags,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func (h *helpdesk) saw(r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	line := r.Method + " " + r.URL.EscapedPath()
	if r.URL.RawQuery != "" {
		line += "?" + r.URL.RawQuery
	}
	h.seen = append(h.seen, line)
	h.header = append(h.header, r.Header.Clone())
}

func (h *helpdesk) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /openapi.yaml", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "testdata/helpdesk.yaml") })
	mux.HandleFunc("GET /parts.yaml", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "testdata/parts.yaml") })
	mux.HandleFunc("GET /v1/tickets", func(w http.ResponseWriter, r *http.Request) {
		h.saw(r)
		writeJSON(w, http.StatusOK, []ticket{{1, "Printer", "open", []string{"vip"}}, {2, "Mail", "closed", nil}})
	})
	mux.HandleFunc("POST /v1/tickets", func(w http.ResponseWriter, r *http.Request) {
		h.saw(r)
		var in struct {
			Title string   `json:"title"`
			Tags  []string `json:"tags"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, ticket{3, in.Title, "open", in.Tags})
	})
	mux.HandleFunc("GET /v1/tickets/{id}", func(w http.ResponseWriter, r *http.Request) {
		h.saw(r)
		if r.PathValue("id") != "1" {
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "no ticket " + r.PathValue("id")})
			return
		}
		writeJSON(w, http.StatusOK, ticket{1, "Printer", "open", nil})
	})
	mux.HandleFunc("DELETE /v1/tickets/{id}", func(w http.ResponseWriter, r *http.Request) {
		h.saw(r)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /v1/tickets/{id}/notes", func(w http.ResponseWriter, r *http.Request) {
		h.saw(r)
		r.ParseForm()
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, "noted on %s: %s", r.PathValue("id"), r.PostForm.Get("text"))
	})
	mux.HandleFunc("GET /v1/tags/{tag}", func(w http.ResponseWriter, r *http.Request) {
		h.saw(r)
		writeJSON(w, http.StatusOK, []int{1})
	})
	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, r *http.Request) {
		h.saw(r)
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, "ok")
	})
	return mux
}

// helpdeskServer serves a helpdesk over HTTP until the test ends.
func helpdeskServer(t *testing.T) (*helpdesk, *httptest.Server) {
	desk := &helpdesk{}
	srv := httptest.NewServer(desk.handler())
	t.Cleanup(srv.Close)
	return desk, srv
}

func TestOpenAPI(t *testing.T) {
	desk, srv := helpdeskServer(t)
	// The document is under the URL, at /openapi.yaml, and its server, /v1,
	// is relative to it.
	rest, err := OpenAPI(context.Background(), API{Name: "helpdesk", Location: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	cs := connectMCP(t, Config{Files: files(t), ExecOptions: std()}, Server(ordersServer(newShop())), rest)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		var wants []string
		switch tool.Name {
		case SearchTool:
			wants = []string{
				"The API has 1 service with 5 RPCs, and 1 REST API with 7 operations.\n",
				"- /orders.v1.OrderService/GetOrder: GetOrder returns an order.\n",
				"\nhelpdesk: Help Desk, REST at " + srv.URL + "/v1\n",
				"- helpdesk.listTickets (GET /tickets): List the tickets\n",
				"- helpdesk.POST /tickets/{id}/notes: Add a note to a ticket\n",
				"- helpdesk.health (GET /health)\n",
				`the name of an operation, such as "petstore.getPetById"`,
			}
		case ExecuteTool:
			wants = []string{`api.call("/package.Service/Method", {"field": value})`, `api.call("petstore.getPetById", {"petId": 1})`, "HTTP 404 Not Found"}
			if tool.Annotations.OpenWorldHint != nil {
				t.Errorf("the world of execute, with a REST API, is closed")
			}
		}
		for _, want := range wants {
			if !strings.Contains(tool.Description, want) {
				t.Errorf("the description of %s has no %q:\n%s", tool.Name, want, tool.Description)
			}
		}
		if strings.Contains(tool.Description, "upload") {
			t.Errorf("the description of %s has the operation that the programs cannot call:\n%s", tool.Name, tool.Description)
		}
	}

	if got := value(t, cs, SearchTool, `import api
[h["name"] for h in api.search("ticket open")]`); got != "['helpdesk.openTicket']" {
		t.Errorf("search: %s", got)
	}
	if got := value(t, cs, SearchTool, `api.search("note says")`); got != `[{'name': 'helpdesk.POST /tickets/{id}/notes', 'doc': 'POST /tickets/{id}/notes\nAdd a note to a ticket', 'call': 'api.call("helpdesk.POST /tickets/{id}/notes", id: int, body: PostTicketsIdNotesBody = ...) -> str'}]` {
		t.Errorf("search of a property of the body: %s", got)
	}

	want := strings.ReplaceAll(`# List the tickets
#
# Returns the tickets, newest first.
# GET URL/v1/tickets, no side effects.
api.call("helpdesk.listTickets", ListTicketsRequest) -> list[Ticket]

class ListTicketsRequest(TypedDict):
    status: NotRequired[helpdesk_Status]  # in the query
    tag: NotRequired[list[str]]  # in the query. Tickets with every tag.
    limit: NotRequired[int]  # in the query; default 20

# A ticket of the help desk.
class Ticket(TypedDict):  # helpdesk.Ticket
    id: int
    title: str
    status: helpdesk_Status
    assignee: NotRequired[str | None]  # Who works on it.
    customer: NotRequired[TicketCustomer]
    opened: NotRequired[str]  # an RFC 3339 time, such as 2026-01-02T15:04:05Z. When it was opened.
    tags: NotRequired[list[str]]

# Whether a ticket is open.
helpdesk_Status = Literal["open", "closed"]  # helpdesk.Status

# Who asked.
class TicketCustomer(TypedDict):
    name: str
    email: NotRequired[str]
`, "URL", srv.URL)
	if got := unrepr(t, value(t, cs, SearchTool, `api.describe("helpdesk.listTickets")`)); got != want {
		t.Errorf("describe of an operation:\n%s\nwant\n%s", got, want)
	}
	for _, c := range []struct{ name, want string }{
		{"helpdesk.getTicket", `api.call("helpdesk.getTicket", GetTicketRequest) -> Ticket

GetTicketRequest = TypedDict("GetTicketRequest", {
    "id": int,  # in the path. The number of the ticket.
    "X-Request-ID": NotRequired[str],  # a header
})
`},
		{"helpdesk.openTicket", `api.call("helpdesk.openTicket", OpenTicketRequest) -> Ticket

class OpenTicketRequest(TypedDict):
    body: NewTicket  # the body, application/json
`},
		{"helpdesk.openTicket", `
class NewTicket(TypedDict):  # helpdesk.NewTicket
    title: str  # What it is about.
    tags: NotRequired[list[str]]  # The tags of the ticket.
`},
		{"POST /tickets/{id}/notes", `api.call("helpdesk.POST /tickets/{id}/notes", PostTicketsIdNotesRequest) -> str

class PostTicketsIdNotesRequest(TypedDict):
    id: int  # in the path
    body: NotRequired[PostTicketsIdNotesBody]  # the body, application/x-www-form-urlencoded

class PostTicketsIdNotesBody(TypedDict):
    text: str  # What the note says.
`},
		{"helpdesk.closeTicket", "# DELETE " + srv.URL + "/v1/tickets/{id}, idempotent.\n" + `api.call("helpdesk.closeTicket", CloseTicketRequest) -> None`},
		{"helpdesk.health", "# GET " + srv.URL + "/v1/health, no side effects.\n" + `api.call("helpdesk.health") -> str` + "\n"},
		{"helpdesk", "# helpdesk: Help Desk 1.2.0, REST at " + srv.URL + "/v1\n#\n# The tickets of the help desk.\n"},
		{"helpdesk", "\n# The numbers of the tickets with a tag. GET /tags/{tag}, no side effects. Deprecated.\n" + `api.call("helpdesk.taggedTickets", TaggedTicketsRequest) -> list[int]` + "\n"},
		{"helpdesk", "\n# The programs cannot call these operations:\n# - POST /upload: its body is multipart/form-data, which the programs cannot send\n"},
		{"Ticket", "# A ticket of the help desk.\nclass Ticket(TypedDict):  # helpdesk.Ticket\n"},
		{"helpdesk.Status", `helpdesk_Status = Literal["open", "closed"]  # helpdesk.Status` + "\n"},
		{"helpdesk_Status", `helpdesk_Status = Literal["open", "closed"]  # helpdesk.Status` + "\n"},
	} {
		got := unrepr(t, value(t, cs, SearchTool, fmt.Sprintf("api.describe(%q)", c.name)))
		if !strings.Contains(got, c.want) {
			t.Errorf("describe(%q) has no\n%s\nin\n%s", c.name, c.want, got)
		}
	}
	if got := value(t, cs, SearchTool, `s = api.spec()
o = [o for o in s["apis"][0]["operations"] if o["name"] == "helpdesk.listTickets"][0]
(s["apis"][0]["name"], o["name"], o["method"], o["path"], o["idempotency"],
 [(p["name"], p["in"], p["type"], p["required"]) for p in o["parameters"]], o["body"], o["response"],
 s["schemas"]["helpdesk_Status"]["type"], [f["name"] for f in s["schemas"]["Ticket"]["fields"]], len(s["services"]))`); got != `('helpdesk', 'helpdesk.listTickets', 'GET', '/tickets', 'no_side_effects', [('status', 'query', 'helpdesk_Status', False), ('tag', 'query', 'list[str]', False), ('limit', 'query', 'int', False)], None, 'list[Ticket]', 'Literal["open", "closed"]', ['id', 'title', 'status', 'assignee', 'customer', 'opened', 'tags'], 1)` {
		t.Errorf("spec: %s", got)
	}

	if got := value(t, cs, ExecuteTool, `import api
out = []
out.append([t["id"] for t in api.call("helpdesk.listTickets", status="open", tag=["vip", "eu"], limit=5)])
t = api.call("helpdesk.openTicket", body={"title": "Printer", "tags": ["office"]})
out.append((t["id"], t["title"], t["tags"]))
out.append(api.call("helpdesk.getTicket", {"id": 1, "X-Request-ID": "r-1"})["title"])
out.append(api.call("helpdesk.closeTicket", id=2))
out.append(api.call("helpdesk.POST /tickets/{id}/notes", id=1, body={"text": "on it"}))
out.append(api.call("helpdesk.health"))
out.append(api.call("GET /tags/{tag}", tag="a b/c"))
out.append(api.call("/orders.v1.OrderService/GetOrder", id=1)["customer"])
out`); got != `[[1, 2], (3, 'Printer', ['office']), 'Printer', None, 'noted on 1: on it', 'ok', [1], 'ann']` {
		t.Errorf("execute: %s", got)
	}
	desk.mu.Lock()
	seen, header := slices.Clone(desk.seen), slices.Clone(desk.header)
	desk.mu.Unlock()
	if want := []string{
		"GET /v1/tickets?limit=5&status=open&tag=vip&tag=eu",
		"POST /v1/tickets",
		"GET /v1/tickets/1",
		"DELETE /v1/tickets/2",
		"POST /v1/tickets/1/notes",
		"GET /v1/health",
		"GET /v1/tags/a%20b%2Fc",
	}; !slices.Equal(seen, want) {
		t.Errorf("the help desk saw\n%q\nwant\n%q", seen, want)
	} else {
		for i, c := range []struct{ key, want string }{
			{"Accept", "application/json"},
			{"Content-Type", "application/json"},
			{"X-Request-Id", "r-1"},
			{"Authorization", ""},
			{"Content-Type", "application/x-www-form-urlencoded"},
			{"Accept", "text/plain"},
		} {
			if got := header[i].Get(c.key); got != c.want {
				t.Errorf("call %d, %s: the header %s is %q, want %q", i, seen[i], c.key, got, c.want)
			}
		}
	}

	if got := value(t, cs, ExecuteTool, `import api
out = []
for name, kw in [
    ("helpdesk.getTicket", {"id": 99}),
    ("helpdesk.getTicket", {"id": 1, "colour": "red"}),
    ("helpdesk.getTicket", {}),
    ("helpdesk.getticket", {}),
    ("helpdesk.missing", {}),
    ("helpdesk.taggedTickets", {"tag": ".."}),
    ("helpdesk.openTicket", {"body": None}),
    ("helpdesk.listTickets", {"tag": [{"a": 1}]}),
]:
    try:
        api.call(name, **kw)
    except api.ToolError as e:
        out.append(str(e))
out`); got != `['HTTP 404 Not Found: {"message":"no ticket 99"}', 'the request of helpdesk.getTicket has no colour: see describe("helpdesk.getTicket")', 'the request of helpdesk.getTicket needs id: see describe("helpdesk.getTicket")', 'no RPC or operation helpdesk.getticket: did you mean helpdesk.getTicket?', 'no RPC or operation helpdesk.missing: find them with api.search', 'the parameter tag of helpdesk.taggedTickets: ".." is not a segment of a path', 'the request of helpdesk.openTicket needs body: see describe("helpdesk.openTicket")', 'the parameter tag of helpdesk.listTickets: it is not a str, a number, a bool, or a list or a dict of them']` {
		t.Errorf("errors: %s", got)
	}
}

// unrepr returns the str whose repr is s, as value returns the str of describe.
func unrepr(t *testing.T, s string) string {
	t.Helper()
	if len(s) < 2 || s[0] != '\'' {
		t.Fatalf("not the repr of a str: %s", s)
	}
	var out string
	if err := json.Unmarshal([]byte(`"`+strings.NewReplacer(`\'`, `'`, `"`, `\"`).Replace(s[1:len(s)-1])+`"`), &out); err != nil {
		t.Fatalf("%v: %s", err, s)
	}
	return out
}

// callTool returns the call function of the programs of execute.
func callTool(t *testing.T, sources ...Source) orochi.Tool {
	t.Helper()
	h, err := newHandler(Config{ExecOptions: std()}, sources)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range h.execute.Tools {
		if tool.Name == "call" {
			return tool
		}
	}
	t.Fatal("no call")
	return orochi.Tool{}
}

func TestOpenAPIFile(t *testing.T) {
	_, srv := helpdeskServer(t)
	if _, err := OpenAPI(context.Background(), API{Location: "testdata/helpdesk.yaml"}); err == nil || !strings.Contains(err.Error(), `its server "/v1" is relative to its URL, which it has not: set Server`) {
		t.Errorf("a file whose server is relative: %v", err)
	}
	// The document refers to the file parts.yaml, beside it.
	rest, err := OpenAPI(context.Background(), API{Location: "testdata/helpdesk.yaml", Server: srv.URL + "/v1"})
	if err != nil {
		t.Fatal(err)
	}
	cat, err := newCatalog([]Source{rest}, nil, nil, "api")
	if err != nil {
		t.Fatal(err)
	}
	got, err := cat.describe("help_desk.openTicket")
	if err != nil || !strings.Contains(got, "    tags: NotRequired[list[str]]  # The tags of the ticket.\n") {
		t.Errorf("describe of an operation of a file, named by its title: %v\n%s", err, got)
	}
	if !strings.HasPrefix(cat.overview(), "The API has 1 REST API with 7 operations.\n") {
		t.Errorf("the overview:\n%s", cat.overview())
	}
	call := callTool(t, rest)
	if out, err := call.Call(context.Background(), `{"procedure": "help_desk.health"}`); err != nil || out != `"ok"` {
		t.Errorf("health: %s, %v", out, err)
	}
	h, err := newHandler(Config{ExecOptions: std()}, []Source{rest})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(h.executeDescription, "server-streaming") || !strings.Contains(h.executeDescription, "- Find the operations and how to call them with search first") || h.kinds != "operations" {
		t.Errorf("the description of execute with only a REST API:\n%s", h.executeDescription)
	}

	// The servers of an operation and of a path come before those of the
	// document, with the defaults of their variables.
	servers, err := OpenAPI(context.Background(), API{Name: "servers", Document: []byte(`openapi: 3.0.3
info: {title: Servers, version: "1"}
servers:
  - url: https://{region}.example.com/{base}
    variables:
      region: {default: eu}
      base: {default: v2}
paths:
  /a:
    get: {operationId: a, responses: {"200": {description: ok}}}
  /b:
    servers: [{url: https://b.example.com}]
    get: {operationId: b, responses: {"200": {description: ok}}}
    post:
      operationId: c
      servers: [{url: https://c.example.com/x}]
      responses: {"200": {description: ok}}
`)})
	if err != nil {
		t.Fatal(err)
	}
	var bases []string
	for _, o := range servers.apis[0].ops {
		bases = append(bases, o.name+" "+o.base.String())
	}
	if want := []string{"servers.a https://eu.example.com/v2", "servers.b https://b.example.com", "servers.c https://c.example.com/x"}; !slices.Equal(bases, want) {
		t.Errorf("the servers: %q, want %q", bases, want)
	}

	// A document from the network cannot refer to a file.
	abs, err := filepath.Abs("testdata/parts.yaml")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := os.ReadFile("testdata/helpdesk.yaml")
	if err != nil {
		t.Fatal(err)
	}
	doc = []byte(strings.ReplaceAll(string(doc), "'parts.yaml#", "'"+(&url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}).String()+"#"))
	if _, err := OpenAPI(context.Background(), API{Location: srv.URL + "/openapi.yaml", Document: doc}); err == nil || !strings.Contains(err.Error(), "which is not read") {
		t.Errorf("a document from the network that refers to a file: %v", err)
	}
}

func TestOpenAPISwagger(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	mux := http.NewServeMux()
	auth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer billing-token" {
				http.Error(w, "who are you?", http.StatusUnauthorized)
				return
			}
			next(w, r)
		}
	}
	mux.HandleFunc("GET /swagger.json", auth(func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "testdata/billing.json") }))
	mux.HandleFunc("GET /api/invoices/{customer}", auth(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path+"?"+r.URL.RawQuery)
		mu.Unlock()
		writeJSON(w, http.StatusOK, []map[string]any{{"number": "A-1", "amount": 1200, "paid": true}})
	}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	header := http.Header{"Authorization": {"Bearer billing-token"}}

	// Without Server, the request for the document carries no Header.
	_, err := OpenAPI(context.Background(), API{Name: "billing", Location: srv.URL + "/swagger.json", Header: header})
	if err == nil || !strings.Contains(err.Error(), "401 Unauthorized: set Server, so that the requests to its origin carry Header") {
		t.Errorf("a document that needs Header, without Server: %v", err)
	}
	rest, err := OpenAPI(context.Background(), API{Name: "billing", Location: srv.URL + "/swagger.json", Server: srv.URL + "/api", Header: header})
	if err != nil {
		t.Fatal(err)
	}
	cat, err := newCatalog([]Source{rest}, nil, nil, "api")
	if err != nil {
		t.Fatal(err)
	}
	got, err := cat.describe("billing.listInvoices")
	want := `# List the invoices of a customer
# GET ` + srv.URL + `/api/invoices/{customer}, no side effects.
api.call("billing.listInvoices", ListInvoicesRequest) -> list[Invoice]

class ListInvoicesRequest(TypedDict):
    customer: str  # in the path
    paid: NotRequired[bool]  # in the query. Only the paid ones, or only the others.

class Invoice(TypedDict):  # billing.Invoice
    number: str
    amount: int  # In cents.
    paid: NotRequired[bool]
`
	if err != nil || got != want {
		t.Errorf("describe of a Swagger 2.0 operation: %v\n%s\nwant\n%s", err, got, want)
	}
	call := callTool(t, rest)
	out, err := call.Call(context.Background(), `{"procedure": "billing.listInvoices", "customer": "ann", "paid": false}`)
	if err != nil || out != `[{"amount":1200,"number":"A-1","paid":true}]` {
		t.Errorf("listInvoices: %q, %v", out, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"/api/invoices/ann?paid=false"}; !slices.Equal(seen, want) {
		t.Errorf("the billing saw %q, want %q", seen, want)
	}

	// A document with a host, given with no location.
	doc, err := os.ReadFile("testdata/billing.json")
	if err != nil {
		t.Fatal(err)
	}
	hosted, err := OpenAPI(context.Background(), API{Document: []byte(strings.Replace(string(doc), `"basePath"`, `"host": "billing.example", "schemes": ["https"], "basePath"`, 1))})
	if err != nil {
		t.Fatal(err)
	}
	if r := hosted.apis[0]; r.name != "billing" || r.server != "https://billing.example/api" || r.ops[0].base.String() != "https://billing.example/api" {
		t.Errorf("a Swagger 2.0 document with a host: %s at %s", r.name, r.server)
	}
}

func TestOpenAPIHeaders(t *testing.T) {
	desk, srv := helpdeskServer(t)
	ctx := context.WithValue(context.Background(), runKey{}, &run{header: http.Header{"Authorization": {"Bearer user"}}})
	for _, c := range []struct {
		forward []string
		header  http.Header
		want    string
	}{
		{nil, nil, ""},
		{[]string{"Authorization"}, nil, "Bearer user"},
		{[]string{"authorization"}, http.Header{"authorization": {"Bearer api"}}, "Bearer api"},
	} {
		rest, err := OpenAPI(context.Background(), API{Name: "helpdesk", Location: srv.URL + "/openapi.yaml", Header: c.header})
		if err != nil {
			t.Fatal(err)
		}
		rest.Header = c.forward
		if _, err := callTool(t, rest).Call(ctx, `{"procedure": "helpdesk.health"}`); err != nil {
			t.Fatal(err)
		}
		desk.mu.Lock()
		got := desk.header[len(desk.header)-1].Values("Authorization")
		desk.mu.Unlock()
		if strings.Join(got, ",") != c.want {
			t.Errorf("forward %q, header %v: Authorization %q, want %q", c.forward, c.header, got, c.want)
		}
	}
}

// A redirect to another origin carries no header of the API, neither for the
// document nor for a call, nor a header of the MCP request.
func TestOpenAPIRedirect(t *testing.T) {
	var mu sync.Mutex
	var leaked []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		leaked = append(leaked, r.URL.Path+" "+r.Header.Get("X-Api-Key")+r.Header.Get("X-User"))
		mu.Unlock()
		if r.URL.Path == "/doc.yaml" {
			w.Header().Set("Content-Type", "application/yaml")
			w.Write([]byte(redirectDoc))
			return
		}
		writeJSON(w, 200, "elsewhere")
	}))
	t.Cleanup(other.Close)
	var seen []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path+" "+r.Header.Get("X-Api-Key")+r.Header.Get("X-User"))
		mu.Unlock()
		switch r.URL.Path {
		case "/openapi.yaml":
			http.Redirect(w, r, other.URL+"/doc.yaml", http.StatusFound)
		case "/away":
			http.Redirect(w, r, other.URL+"/away", http.StatusTemporaryRedirect)
		case "/home":
			http.Redirect(w, r, "/here", http.StatusFound)
		default:
			writeJSON(w, 200, "here")
		}
	}))
	t.Cleanup(api.Close)
	rest, err := OpenAPI(context.Background(), API{Name: "r", Location: api.URL + "/openapi.yaml", Server: api.URL, Header: http.Header{"X-Api-Key": {"k3y"}}})
	if err != nil {
		t.Fatal(err)
	}
	rest.Header = []string{"X-User"}
	ctx := context.WithValue(context.Background(), runKey{}, &run{header: http.Header{"X-User": {"ann"}}})
	call := callTool(t, rest)
	for name, want := range map[string]string{"r.away": `"elsewhere"`, "r.home": `"here"`} {
		if out, err := call.Call(ctx, `{"procedure": "`+name+`"}`); err != nil || out != want {
			t.Errorf("%s: %s, %v, want %s", name, out, err, want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	slices.Sort(seen)
	slices.Sort(leaked)
	if want := []string{"/away k3yann", "/here k3yann", "/home k3yann", "/openapi.yaml k3y"}; !slices.Equal(seen, want) {
		t.Errorf("the API saw %q, want %q", seen, want)
	}
	if want := []string{"/away ", "/doc.yaml "}; !slices.Equal(leaked, want) {
		t.Errorf("the other origin saw %q, want %q", leaked, want)
	}
}

const redirectDoc = `openapi: 3.1.0
info: {title: R, version: "1"}
paths:
  /away:
    get: {operationId: away, responses: {"200": {description: ok, content: {application/json: {schema: {type: string}}}}}}
  /home:
    get: {operationId: home, responses: {"200": {description: ok, content: {application/json: {schema: {type: string}}}}}}
`

func TestReadCatalog(t *testing.T) {
	t.Setenv("CONNECTGO_TEST_TOKEN", "t0k")
	apis, err := ReadCatalog([]byte(`# as mcpizer has it
schema_sources:
  - https://petstore3.swagger.io/api/v3/openapi.json
  - url: github://acme/specs/billing.yaml@v2
    name: billing
    server: https://billing.example/api
    headers:
      Authorization: Bearer ${CONNECTGO_TEST_TOKEN}
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(apis) != 2 || apis[0].Location != "https://petstore3.swagger.io/api/v3/openapi.json" || apis[0].Name != "" || apis[0].Header != nil ||
		apis[1].Location != "github://acme/specs/billing.yaml@v2" || apis[1].Name != "billing" || apis[1].Server != "https://billing.example/api" ||
		apis[1].Header.Get("Authorization") != "Bearer t0k" {
		t.Errorf("the APIs: %+v", apis)
	}
	if apis, err := ReadCatalog([]byte(`["a.yaml", {"url": "b.json"}]`)); err != nil || len(apis) != 2 || apis[1].Location != "b.json" {
		t.Errorf("a list in JSON: %+v, %v", apis, err)
	}
	for _, c := range []struct{ catalog, want string }{
		{"schema_sources:\n  - grpc://localhost:50051\n", "the entry 1 of the catalog: grpc://localhost:50051 is a gRPC or Connect service"},
		{"- url: https://x.example/eliza.proto\n  server: https://demo.connectrpc.com\n", "is a gRPC or Connect service"},
		{"- url: https://x.example/api.yaml\n  type: connect\n", "is a gRPC or Connect service"},
		{"- url: https://x.example/api.yaml\n  headers:\n    Authorization: Bearer ${CONNECTGO_TEST_UNSET}\n", "the environment variable CONNECTGO_TEST_UNSET is not set"},
		{"- name: nameless\n", "it has no url"},
		{"apis: []\n", "the catalog has no schema_sources"},
		{"12\n", "the catalog is not a list of OpenAPI documents"},
	} {
		if _, err := ReadCatalog([]byte(c.catalog)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.catalog, err, c.want)
		}
	}
}

func TestOpenAPIErrors(t *testing.T) {
	for _, c := range []struct{ location, want string }{
		{"github://acme/specs/api/billing.yaml@v2", "https://raw.githubusercontent.com/acme/specs/v2/api/billing.yaml"},
		{"github://acme/specs/billing.yaml", "https://raw.githubusercontent.com/acme/specs/HEAD/billing.yaml"},
	} {
		if u, err := location(c.location); err != nil || u.String() != c.want {
			t.Errorf("%s: %v, %v", c.location, u, err)
		}
	}
	if _, err := location("github://acme/specs"); err == nil {
		t.Error("github:// with no path")
	}
	nothing := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(nothing.Close)
	_, srv := helpdeskServer(t)
	for _, c := range []struct {
		apis []API
		want string
	}{
		{[]API{{Location: nothing.URL}}, "no OpenAPI document at " + nothing.URL + ", which answered 404 Not Found, nor under it at /openapi.json"},
		{[]API{{Location: nothing.URL + "/openapi.json"}}, "the OpenAPI document " + nothing.URL + "/openapi.json: 404 Not Found"},
		{[]API{{Name: "a"}}, "an API has no Location and no Document"},
		{[]API{{Location: srv.URL, Server: "ftp://x"}}, `the server "ftp://x" of ` + srv.URL + " is not an http or https URL"},
		{[]API{{Location: srv.URL, Name: "help-desk"}}, `the name "help-desk" of its API is not letters, digits and _`},
		{[]API{{Location: srv.URL}, {Location: srv.URL + "/openapi.yaml"}}, "two APIs are named help_desk: set Name"},
		{[]API{{Document: []byte(`{"openapi": "3.1.0", "info": {"title": "日本語", "version": "1"}, "paths": {}}`)}}, "its title gives no name to its API: set Name"},
		{[]API{{Document: []byte(`{"openapi": "3.1.0", "info": {"title": "Empty", "version": "1"}, "servers": [{"url": "https://x.example"}], "paths": {}}`)}}, "it has no operation that the programs can call"},
		{[]API{{Document: []byte(`{"swagger": "1.2"}`)}}, "it is not an OpenAPI 3 or Swagger 2.0 document"},
	} {
		if _, err := OpenAPI(context.Background(), c.apis...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.apis, err, c.want)
		}
	}
	rest, err := OpenAPI(context.Background(), API{Name: "helpdesk", Location: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewServer(Config{ExecOptions: std()}, rest, rest); err == nil || !strings.Contains(err.Error(), "two APIs are named helpdesk") {
		t.Errorf("two sources with an API of the same name: %v", err)
	}
	if _, err := NewServer(Config{ExecOptions: std()}, Source{}); err == nil || !strings.Contains(err.Error(), "a Source has no Client") {
		t.Errorf("an empty Source: %v", err)
	}
}

// A document from the network reads the documents of its origin alone, and
// a file reads no file URL, which a document from the network could give.
func TestOpenAPIRefs(t *testing.T) {
	abs, err := filepath.Abs("testdata/parts.yaml")
	if err != nil {
		t.Fatal(err)
	}
	fileURL := (&url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}).String()
	var mu sync.Mutex
	var reached []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reached = append(reached, r.URL.Path)
		mu.Unlock()
		w.Write([]byte(schemasDoc(`{type: string}`)))
	}))
	t.Cleanup(other.Close)
	docs := map[string]string{
		"/far.yaml":       refDoc(other.URL + "/x.yaml"),
		"/redirect.yaml":  refDoc("moved.yaml"),
		"/near.yaml":      refDoc("x.yaml"),
		"/x.yaml":         schemasDoc(`{type: integer}`),
		"/shared.yaml":    schemasDoc(`{$ref: '` + fileURL + `#/components/schemas/Tagged'}`),
		"/shared-ok.yaml": schemasDoc(`{type: boolean}`),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved.yaml" {
			http.Redirect(w, r, other.URL+"/x.yaml", http.StatusFound)
			return
		}
		doc, ok := docs[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(doc))
	}))
	t.Cleanup(srv.Close)
	ctx := context.Background()
	for _, c := range []struct{ location, want string }{
		{srv.URL + "/far.yaml", "of another origin, which is not read: give the documents as files"},
		{srv.URL + "/redirect.yaml", "redirects to " + other.URL + "/x.yaml, of another origin, which is not read"},
	} {
		if _, err := OpenAPI(ctx, API{Name: "refs", Location: c.location}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.location, err, c.want)
		}
	}
	rest, err := OpenAPI(ctx, API{Name: "refs", Location: srv.URL + "/near.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	if o := rest.apis[0].ops[0]; o.result == nil || o.result.Value == nil || !o.result.Value.Type.Is("integer") {
		t.Errorf("the result of a reference to a document of the same origin: %+v", o.result)
	}
	mu.Lock()
	if len(reached) != 0 {
		t.Errorf("the other origin was reached: %q", reached)
	}
	mu.Unlock()

	// A file can refer to a document from the network, which cannot refer
	// to a file in turn.
	dir := t.TempDir()
	for name, target := range map[string]string{"ok.yaml": srv.URL + "/shared-ok.yaml", "bad.yaml": srv.URL + "/shared.yaml", "url.yaml": fileURL} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(refDoc(target)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := OpenAPI(ctx, API{Name: "refs", Location: filepath.Join(dir, "ok.yaml"), Server: "https://refs.example"}); err != nil {
		t.Errorf("a file that refers to a document from the network: %v", err)
	}
	for _, name := range []string{"bad.yaml", "url.yaml"} {
		if _, err := OpenAPI(ctx, API{Name: "refs", Location: filepath.Join(dir, name), Server: "https://refs.example"}); err == nil || !strings.Contains(err.Error(), "is not read: refer to the file by its path") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// refDoc returns a document whose operation returns the schema X of target.
func refDoc(target string) string {
	return `openapi: 3.1.0
info: {title: Refs, version: "1"}
paths:
  /x:
    get:
      operationId: x
      responses:
        "200":
          description: ok
          content: {application/json: {schema: {$ref: '` + target + `#/components/schemas/X'}}}
`
}

// schemasDoc returns a document of the schema X alone.
func schemasDoc(schema string) string {
	return "openapi: 3.1.0\ninfo: {title: Schemas, version: \"1\"}\npaths: {}\ncomponents:\n  schemas:\n    X: " + schema + "\n"
}

// A value of a cookie cannot add another cookie.
func TestCookieParam(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Cookie"))
		writeJSON(w, 200, nil)
	}))
	t.Cleanup(srv.Close)
	rest, err := OpenAPI(context.Background(), API{Name: "c", Server: srv.URL, Document: []byte(`openapi: 3.1.0
info: {title: C, version: "1"}
paths:
  /me:
    get:
      operationId: me
      parameters:
        - {name: session, in: cookie, schema: {type: string}}
        - {name: ids, in: cookie, schema: {type: array, items: {type: string}}, explode: false}
      responses: {"204": {description: ok}}
`)})
	if err != nil {
		t.Fatal(err)
	}
	call := callTool(t, rest)
	if _, err := call.Call(context.Background(), `{"procedure": "c.me", "session": "x; admin=1", "ids": ["a", "b,c"]}`); err != nil {
		t.Fatal(err)
	}
	if want := []string{"session=x%3B%20admin=1; ids=a,b%2Cc"}; !slices.Equal(got, want) {
		t.Errorf("the cookies %q, want %q", got, want)
	}
}

func TestParamStyles(t *testing.T) {
	list := []any{"blue", "black"}
	obj := map[string]any{"R": json.Number("100"), "G": json.Number("200")}
	for _, c := range []struct {
		style   string
		explode bool
		v       any
		want    string
	}{
		{"simple", false, "a b/c", "a%20b%2Fc"},
		{"simple", false, list, "blue,black"},
		{"simple", true, list, "blue,black"},
		{"simple", false, obj, "G,200,R,100"},
		{"simple", true, obj, "G=200,R=100"},
		{"label", false, "x", ".x"},
		{"label", false, list, ".blue,black"},
		{"label", true, list, ".blue.black"},
		{"label", true, obj, ".G=200.R=100"},
		{"matrix", false, json.Number("5"), ";color=5"},
		{"matrix", false, list, ";color=blue,black"},
		{"matrix", true, list, ";color=blue;color=black"},
		{"matrix", false, obj, ";color=G,200,R,100"},
		{"matrix", true, obj, ";G=200;R=100"},
		{"simple", false, true, "true"},
	} {
		p := &param{name: "color", in: "path", style: c.style, explode: c.explode}
		if got, err := p.text(c.v, true); err != nil || got != c.want {
			t.Errorf("%s, explode %v, %v: %q, %v, want %q", c.style, c.explode, c.v, got, err, c.want)
		}
	}
	for _, c := range []struct {
		style   string
		explode bool
		v       any
		want    string
	}{
		{"form", true, "a b", "color=a+b"},
		{"form", true, list, "color=blue&color=black"},
		{"form", false, list, "color=blue%2Cblack"},
		{"form", true, obj, "G=200&R=100"},
		{"form", false, obj, "color=G%2C200%2CR%2C100"},
		{"spaceDelimited", false, list, "color=blue+black"},
		{"pipeDelimited", false, list, "color=blue%7Cblack"},
		{"deepObject", true, obj, "color%5BG%5D=200&color%5BR%5D=100"},
	} {
		p := &param{name: "color", in: "query", style: c.style, explode: c.explode}
		q := url.Values{}
		if err := p.addQuery(q, c.v); err != nil || q.Encode() != c.want {
			t.Errorf("%s, explode %v, %v: %q, %v, want %q", c.style, c.explode, c.v, q.Encode(), err, c.want)
		}
	}
	p := &param{name: "filter", in: "query", json: true}
	q := url.Values{}
	if err := p.addQuery(q, map[string]any{"a": json.Number("1")}); err != nil || q.Get("filter") != `{"a":1}` {
		t.Errorf("a parameter in JSON: %q, %v", q.Get("filter"), err)
	}
	for _, c := range []struct{ contentType, data, want string }{
		{"application/json", `{"a":1}`, `{"a":1}`},
		{"application/problem+json; charset=utf-8", `{"a":1}`, `{"a":1}`},
		{"", `[1]`, `[1]`},
		{"text/plain", `[1]`, `"[1]"`},
		{"text/plain", "ok", `"ok"`},
		{"application/json", "", "null"},
		{"application/octet-stream", "\xff\x00", `"/wA="`},
	} {
		if got := content(c.contentType, []byte(c.data)); got != c.want {
			t.Errorf("content(%q, %q) = %s, want %s", c.contentType, c.data, got, c.want)
		}
	}
}
