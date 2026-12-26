package connectgo

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectinprocess"
	"github.com/i2y/orochi"
	"github.com/i2y/orochi/stdlib"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	codemode "github.com/i2y/orochi-codemode"
	customersv1 "github.com/i2y/orochi-codemode/connectgo/internal/gen/customers/v1"
	"github.com/i2y/orochi-codemode/connectgo/internal/gen/customers/v1/customersv1connect"
	ordersv1 "github.com/i2y/orochi-codemode/connectgo/internal/gen/orders/v1"
	"github.com/i2y/orochi-codemode/connectgo/internal/gen/orders/v1/ordersv1connect"
)

// shop serves the orders, as the server of the tests does.
type shop struct {
	ordersv1connect.UnimplementedOrderServiceHandler
	mu      sync.Mutex
	orders  []*ordersv1.Order
	program []bool // whether a program made each call, by FromProgram
}

func newShop() *shop {
	day := func(d int) *timestamppb.Timestamp {
		return timestamppb.New(time.Date(2026, 12, d, 9, 0, 0, 0, time.UTC))
	}
	return &shop{orders: []*ordersv1.Order{
		{Id: 1, Customer: "ann", Total: 4200, Status: ordersv1.Status_STATUS_OPEN, Created: day(1),
			Items: []*ordersv1.Item{{Sku: "tea", Quantity: 2}}},
		{Id: 2, Customer: "bob", Total: 1500, Status: ordersv1.Status_STATUS_SHIPPED, Created: day(2)},
		{Id: 3, Customer: "ann", Total: 9_000_000_000, Status: ordersv1.Status_STATUS_SHIPPED, Created: day(3)},
		{Id: 4, Customer: "cid", Total: 300, Status: ordersv1.Status_STATUS_OPEN},
	}}
}

func (s *shop) saw(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.program = append(s.program, FromProgram(ctx))
}

func (s *shop) GetOrder(ctx context.Context, req *ordersv1.GetOrderRequest) (*ordersv1.Order, error) {
	s.saw(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.orders {
		if o.Id == req.Id {
			return proto.CloneOf(o), nil
		}
	}
	return nil, connect.Errorf(connect.CodeNotFound, "no order %d", req.Id)
}

func (s *shop) ListOrders(ctx context.Context, req *ordersv1.ListOrdersRequest) (*ordersv1.ListOrdersResponse, error) {
	s.saw(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	res := &ordersv1.ListOrdersResponse{}
	for i := len(s.orders) - 1; i >= 0; i-- {
		o := s.orders[i]
		if o.Customer == req.Customer && (req.Status == ordersv1.Status_STATUS_UNSPECIFIED || o.Status == req.Status) {
			res.Orders = append(res.Orders, proto.CloneOf(o))
		}
	}
	return res, nil
}

func (s *shop) CancelOrder(ctx context.Context, req *ordersv1.CancelOrderRequest) (*ordersv1.Order, error) {
	s.saw(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.orders {
		if o.Id != req.Id {
			continue
		}
		if o.Status != ordersv1.Status_STATUS_OPEN {
			return nil, connect.Errorf(connect.CodeFailedPrecondition, "order %d is %s", o.Id, o.Status)
		}
		o.Status = ordersv1.Status_STATUS_CANCELLED
		return proto.CloneOf(o), nil
	}
	return nil, connect.Errorf(connect.CodeNotFound, "no order %d", req.Id)
}

func (s *shop) WatchOrders(ctx context.Context, req *ordersv1.WatchOrdersRequest, stream ordersv1connect.OrderServiceWatchOrdersServerStream) error {
	s.saw(ctx)
	if req.Customer == "everyone" { // a stream that does not end
		for id := int64(1); ; id++ {
			if err := stream.Send(&ordersv1.Order{Id: id}); err != nil {
				return err
			}
		}
	}
	s.mu.Lock()
	var orders []*ordersv1.Order
	for _, o := range s.orders {
		if o.Customer == req.Customer {
			orders = append(orders, proto.CloneOf(o))
		}
	}
	s.mu.Unlock()
	for _, o := range orders {
		if err := stream.Send(o); err != nil {
			return err
		}
	}
	return nil
}

func (s *shop) GetTotals(ctx context.Context, _ *ordersv1.GetTotalsRequest) (*ordersv1.Totals, error) {
	s.saw(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	t := &ordersv1.Totals{ByCustomer: map[string]int64{}, Count: uint64(len(s.orders))}
	var biggest int64
	for _, o := range s.orders {
		t.ByCustomer[o.Customer] += o.Total
		t.Ids = append(t.Ids, o.Id)
		t.Totals = append(t.Totals, -o.Total)
		biggest = max(biggest, o.Total)
	}
	t.Biggest = wrapperspb.Int64(biggest)
	return t, nil
}

// customers is the service of another team.
type customers struct{}

func (customers) GetCustomer(_ context.Context, req *customersv1.GetCustomerRequest) (*customersv1.Customer, error) {
	if req.Name != "ann" {
		return nil, connect.Errorf(connect.CodeNotFound, "no customer %s", req.Name)
	}
	return &customersv1.Customer{Name: "ann", City: "Kyoto", Points: 120}, nil
}

// requireToken is an interceptor that lets in the calls with the bearer
// token, and records the Authorization of each call in seen.
func requireToken(token string, seen *[]string) connect.ServerInterceptor {
	var mu sync.Mutex
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			info, _ := connect.CallInfoForServerContext(ctx)
			got := info.RequestHeader().Get("Authorization")
			mu.Lock()
			*seen = append(*seen, got)
			mu.Unlock()
			if got != "Bearer "+token {
				return connect.NewError(connect.CodeUnauthenticated, "no valid token")
			}
			return next(ctx, spec, stream)
		}
	}
}

// std returns the options of the Python sessions of the tests: the standard
// library, and the tools.
func std(tools ...orochi.Tool) orochi.ExecOptions {
	return orochi.ExecOptions{Stdlib: stdlib.FS, Tools: tools}
}

func files(t *testing.T) *protoregistry.Files {
	t.Helper()
	set, err := os.ReadFile("testdata/api.binpb")
	if err != nil {
		t.Fatal(err)
	}
	files, err := FilesFromSet(set)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func ordersServer(s *shop, interceptors ...connect.ServerInterceptor) *connect.Server {
	server := connect.NewServer(interceptors...)
	ordersv1connect.RegisterOrderServiceHandler(server, s)
	return server
}

// connectMCP returns a client of the MCP server of cfg and sources, over an
// in-memory transport.
func connectMCP(t *testing.T, cfg Config, sources ...Source) *mcp.ClientSession {
	t.Helper()
	server, err := NewServer(cfg, sources...)
	if err != nil {
		t.Fatal(err)
	}
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

type pyResult struct {
	Stop      string `json:"stop"`
	Stdout    string `json:"stdout"`
	Value     string `json:"value"`
	Exception *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"exception"`
}

// runTool runs code with the tool and returns its Result, and whether the tool
// said that it is an error.
func runTool(t *testing.T, cs *mcp.ClientSession, tool, code string) (pyResult, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: map[string]any{"code": code}})
	if err != nil {
		t.Fatal(err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	var r pyResult
	if err := json.Unmarshal([]byte(text), &r); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	return r, res.IsError
}

// value runs code with the tool and returns the repr of its value, failing
// the test when the program does not finish.
func value(t *testing.T, cs *mcp.ClientSession, tool, code string) string {
	t.Helper()
	r, isError := runTool(t, cs, tool, code)
	if r.Stop != "finished" || isError {
		t.Fatalf("%s: stop %s, error %v, exception %+v, stdout %q", tool, r.Stop, isError, r.Exception, r.Stdout)
	}
	return r.Value
}

func TestTools(t *testing.T) {
	cs := connectMCP(t, Config{Files: files(t), ExecOptions: std()}, Server(ordersServer(newShop())))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) != 2 {
		t.Fatalf("%d tools", len(res.Tools))
	}
	var search, execute *mcp.Tool
	for _, tool := range res.Tools {
		switch tool.Name {
		case SearchTool:
			search = tool
		case ExecuteTool:
			execute = tool
		}
	}
	if search == nil || execute == nil {
		t.Fatalf("tools %v", res.Tools)
	}
	if !search.Annotations.ReadOnlyHint || execute.Annotations.ReadOnlyHint {
		t.Errorf("read-only: search %v, execute %v", search.Annotations.ReadOnlyHint, execute.Annotations.ReadOnlyHint)
	}
	if o := execute.Annotations.OpenWorldHint; o == nil || *o {
		t.Errorf("the world of execute, with only this server, is open: %v", o)
	}
	for _, want := range []string{
		"The API has 1 service with 5 RPCs.\n",
		"orders.v1.OrderService: OrderService keeps the orders of a shop.",
		"- /orders.v1.OrderService/GetOrder: GetOrder returns an order.",
		"- /orders.v1.OrderService/WatchOrders: WatchOrders streams the orders of a customer.",
	} {
		if !strings.Contains(search.Description, want) {
			t.Errorf("the description of search has no %q:\n%s", want, search.Description)
		}
	}
	if strings.Contains(search.Description, "ImportOrders") {
		t.Errorf("the description of search has the client-streaming RPC:\n%s", search.Description)
	}
	if !strings.Contains(execute.Description, `api.call("/package.Service/Method", {"field": value})`) {
		t.Errorf("the description of execute:\n%s", execute.Description)
	}
}

func TestSearchAndDescribe(t *testing.T) {
	cs := connectMCP(t, Config{Files: files(t), ExecOptions: std()}, Server(ordersServer(newShop())))
	if got := value(t, cs, SearchTool, `import api
[h["name"] for h in api.search("CANCEL order")]`); got != "['/orders.v1.OrderService/CancelOrder']" {
		t.Errorf("search: %s", got)
	}
	// A word of the description of a field of the request.
	if got := value(t, cs, SearchTool, `[h["name"] for h in api.search("this status")]`); got != "['/orders.v1.OrderService/ListOrders']" {
		t.Errorf("search by a field: %s", got)
	}
	r, _ := runTool(t, cs, SearchTool, `print(api.describe("orders.v1.OrderService/GetOrder"))`)
	for _, want := range []string{
		"# GetOrder returns an order.\n# Unary, no side effects.\n" + `api.call("/orders.v1.OrderService/GetOrder", GetOrderRequest) -> Order`,
		"class GetOrderRequest(TypedDict):  # orders.v1.GetOrderRequest\n    id: int  # The number of the order.\n",
		"# Order is an order of a customer.\nclass Order(TypedDict):  # orders.v1.Order\n",
		"    total: int  # The total, in yen.\n",
		"    status: Status\n",
		"    created: str | None  # an RFC 3339 time, such as 2026-01-02T15:04:05Z. When the order was placed.\n",
		"    items: list[Item]\n",
		"class Item(TypedDict):  # orders.v1.Item\n    sku: str\n    quantity: int\n",
		"Status = Literal[  # orders.v1.Status\n" + `    "STATUS_UNSPECIFIED",` + "\n" + `    "STATUS_OPEN",  # The order waits to be shipped.`,
	} {
		if !strings.Contains(r.Stdout, want) {
			t.Errorf("describe has no %q:\n%s", want, r.Stdout)
		}
	}
	r, _ = runTool(t, cs, SearchTool, `print(api.describe("Totals"))`)
	for _, want := range []string{
		"    by_customer: dict[str, int]  # The total of each customer.\n",
		"    biggest: int | None  # The biggest total, if there are orders.\n",
		"    ids: list[int]  # The numbers of the orders.\n",
		"class GetTotalsRequest", // not reached from Totals
	} {
		if strings.Contains(r.Stdout, want) != (want != "class GetTotalsRequest") {
			t.Errorf("describe(Totals) and %q:\n%s", want, r.Stdout)
		}
	}
	if got := value(t, cs, SearchTool, `s = api.spec()
m = s["services"][0]["methods"]
[(x["name"], x["server_streaming"], x["idempotency"]) for x in m], s["messages"]["orders.v1.Order"]["fields"][4]`); got != "([('GetOrder', False, 'no_side_effects'), ('ListOrders', False, 'no_side_effects'), ('CancelOrder', False, 'unknown'), ('WatchOrders', True, 'unknown'), ('GetTotals', False, 'no_side_effects')], {'name': 'created', 'type': 'str | None', 'doc': 'an RFC 3339 time, such as 2026-01-02T15:04:05Z. When the order was placed.'})" {
		t.Errorf("spec: %s", got)
	}
	// search cannot call the API.
	r, isError := runTool(t, cs, SearchTool, `api.call("/orders.v1.OrderService/GetOrder", id=1)`)
	if !isError || r.Exception == nil || r.Exception.Type != "AttributeError" {
		t.Errorf("a call in search: error %v, %+v", isError, r.Exception)
	}
}

func TestExecute(t *testing.T) {
	s := newShop()
	cs := connectMCP(t, Config{ExecOptions: std()}, Server(ordersServer(s)))
	if got := value(t, cs, ExecuteTool, `import api
o = api.call("/orders.v1.OrderService/GetOrder", {"id": 1})
o`); got != "{'id': 1, 'customer': 'ann', 'total': 4200, 'status': 'STATUS_OPEN', 'created': '2026-12-01T09:00:00Z', 'items': [{'sku': 'tea', 'quantity': 2}]}" {
		t.Errorf("GetOrder: %s", got)
	}
	// Every field is there, a message that is not set as None, and the
	// names stay for the next program.
	if got := value(t, cs, ExecuteTool, `o2 = api.call("orders.v1.OrderService.GetOrder", id=4)
o2["created"], o2["items"], o["total"]`); got != "(None, [], 4200)" {
		t.Errorf("GetOrder 4: %s", got)
	}
	// Ints that are 64-bit, in a sum, a map, a wrapper and lists.
	if got := value(t, cs, ExecuteTool, `orders = api.call("/orders.v1.OrderService/ListOrders", customer="ann", status="STATUS_SHIPPED")["orders"]
t = api.call("/orders.v1.OrderService/GetTotals")
sum(x["total"] for x in orders), t["by_customer"]["ann"] + 1, t["biggest"] * 2, t["ids"], t["count"], t["totals"][2]`); got != "(9000000000, 9000004201, 18000000000, [1, 2, 3, 4], 4, -9000000000)" {
		t.Errorf("ints: %s", got)
	}
	// A server stream, all of it and the first n.
	if got := value(t, cs, ExecuteTool, `all = api.call("/orders.v1.OrderService/WatchOrders", customer="ann")
first = api.call("/orders.v1.OrderService/WatchOrders", {"customer": "everyone"}, limit=3)
[x["id"] for x in all], [x["id"] for x in first]`); got != "([1, 3], [1, 2, 3])" {
		t.Errorf("stream: %s", got)
	}
	// A mutation, and the error of the next one.
	r, isError := runTool(t, cs, ExecuteTool, `print(api.call("/orders.v1.OrderService/CancelOrder", id=1, reason="late")["status"])
api.call("/orders.v1.OrderService/CancelOrder", id=1)`)
	if !isError || r.Stdout != "STATUS_CANCELLED\n" || r.Exception == nil || r.Exception.Type != "api.ToolError" || r.Exception.Message != "failed_precondition: order 1 is STATUS_CANCELLED" {
		t.Errorf("cancel: error %v, stdout %q, %+v", isError, r.Stdout, r.Exception)
	}
	if got := value(t, cs, ExecuteTool, `out = []
for args in [{"id": 99}, {"id": 1, "colour": "red"}, {"id": "one"}]:
    try:
        api.call("/orders.v1.OrderService/GetOrder", args)
    except api.ToolError as e:
        out.append(str(e))
for p in ["/orders.v1.OrderService/GetOrders", "GetOrder", "/orders.v1.OrderService/ImportOrders"]:
    try:
        api.call(p, id=1)
    except api.ToolError as e:
        out.append(str(e))
out`); got != `['not_found: no order 99', 'the request of /orders.v1.OrderService/GetOrder: unknown field "colour": see describe("/orders.v1.OrderService/GetOrder")', 'the request of /orders.v1.OrderService/GetOrder: invalid value for int64 field id: "one": see describe("/orders.v1.OrderService/GetOrder")', 'no RPC /orders.v1.OrderService/GetOrders: find the procedures with api.search', 'no RPC GetOrder: did you mean /orders.v1.OrderService/GetOrder?', 'no RPC /orders.v1.OrderService/ImportOrders: find the procedures with api.search']` {
		t.Errorf("errors: %s", got)
	}
	if len(s.program) != 9 { // the calls that reached the shop
		t.Errorf("the shop saw %d calls", len(s.program))
	}
	for i, p := range s.program {
		if !p {
			t.Errorf("call %d: FromProgram is false", i)
		}
	}
}

func TestMaxMessages(t *testing.T) {
	cs := connectMCP(t, Config{MaxMessages: 5, ExecOptions: std()}, Server(ordersServer(newShop())))
	r, isError := runTool(t, cs, ExecuteTool, `import api
api.call("/orders.v1.OrderService/WatchOrders", customer="everyone")`)
	if !isError || r.Exception == nil || r.Exception.Message != "resource_exhausted: the stream sent more than 5 messages: take the first ones with limit" {
		t.Errorf("error %v, %+v", isError, r.Exception)
	}
}

// addHeader adds a header to each request of an HTTP client.
type addHeader struct {
	key, value string
}

func (h addHeader) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Add(h.key, h.value) // after a header that the call might carry
	return http.DefaultTransport.RoundTrip(req)
}

// TestSources serves the MCP server over HTTP, with the RPCs of this server,
// which take the token of the MCP request, and of the server of another team,
// which take its own, with a function beside them.
func TestSources(t *testing.T) {
	var mine, theirs []string
	other := connect.NewServer(requireToken("team", &theirs))
	customersv1connect.RegisterCustomerServiceHandler(other, customers{})
	mux := http.NewServeMux()
	connecthttp.Mount(mux, other)
	otherHTTP := httptest.NewServer(mux)
	t.Cleanup(otherHTTP.Close)

	files := files(t)
	// The descriptors of the image, not those of the generated code: the
	// calls take dynamic messages.
	remote, err := Remote(connect.NewClient(connecthttp.NewTransport(
		&http.Client{Transport: addHeader{"Authorization", "Bearer team"}}, otherHTTP.URL)),
		files, "customers.v1.CustomerService")
	if err != nil {
		t.Fatal(err)
	}
	points, err := codemode.Tool("points_value", "Returns the value of points in yen.",
		json.RawMessage(`{"type":"object","properties":{"points":{"type":"integer"}},"required":["points"]}`),
		func(_ context.Context, args string) (string, error) {
			var in struct{ Points int }
			err := json.Unmarshal([]byte(args), &in)
			return jsonInt(in.Points * 5), err
		})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(Config{Files: files, ExecOptions: std(points)},
		Server(ordersServer(newShop(), requireToken("secret", &mine))), remote)
	if err != nil {
		t.Fatal(err)
	}
	// Close blocks while a request runs: the clients, whose cleanups come
	// later and run first, close before it.
	mcpHTTP := httptest.NewServer(handler)
	t.Cleanup(mcpHTTP.Close)

	connectAs := func(token string) *mcp.ClientSession {
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(context.Background(), &mcp.StreamableClientTransport{
			Endpoint:   mcpHTTP.URL,
			HTTPClient: &http.Client{Transport: addHeader{"Authorization", "Bearer " + token}},
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cs.Close() })
		return cs
	}
	cs := connectAs("secret")
	if res, err := cs.ListTools(context.Background(), nil); err != nil {
		t.Fatal(err)
	} else {
		for _, tool := range res.Tools {
			if o := tool.Annotations.OpenWorldHint; tool.Name == ExecuteTool && o != nil && !*o {
				t.Errorf("the world of execute, with another server, is closed")
			}
		}
	}
	if got := value(t, cs, SearchTool, `import api
[h["name"] for h in api.search("customer")]`); got != "['/customers.v1.CustomerService/GetCustomer', '/orders.v1.OrderService/WatchOrders', '/orders.v1.OrderService/ListOrders']" {
		t.Errorf("search: %s", got)
	}
	if got := value(t, cs, SearchTool, `print(api.describe("points_value"))
[h["name"] for h in api.search("yen points")]`); got != "['points_value']" {
		t.Errorf("search for the function: %s", got)
	}
	// A program joins the orders of this server and a customer of the other.
	if got := value(t, cs, ExecuteTool, `import api
orders = api.call("/orders.v1.OrderService/ListOrders", customer="ann")["orders"]
c = api.call("/customers.v1.CustomerService/GetCustomer", name="ann")
c["city"], c["points"] + 1, api.points_value(points=c["points"]), sum(o["total"] for o in orders)`); got != "('Kyoto', 121, 600, 9000004200)" {
		t.Errorf("join: %s", got)
	}
	if strings.Join(mine, ",") != "Bearer secret" || strings.Join(theirs, ",") != "Bearer team" {
		t.Errorf("the tokens that the servers saw: this one %q, the other %q", mine, theirs)
	}
	// Another MCP session, with a wrong token: this server refuses the
	// call; the other still takes its own token.
	cs = connectAs("wrong")
	r, isError := runTool(t, cs, ExecuteTool, `import api
print(api.call("/customers.v1.CustomerService/GetCustomer", name="ann")["city"])
api.call("/orders.v1.OrderService/GetOrder", id=1)`)
	if !isError || r.Stdout != "Kyoto\n" || r.Exception == nil || r.Exception.Message != "unauthenticated: no valid token" {
		t.Errorf("a wrong token: error %v, stdout %q, %+v", isError, r.Stdout, r.Exception)
	}
	if got := theirs[len(theirs)-1]; got != "Bearer team" {
		t.Errorf("the other server saw %q", got)
	}
}

func jsonInt(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestMCPTools(t *testing.T) {
	// The other MCP server, with a tool.
	other := mcp.NewServer(&mcp.Implementation{Name: "weather"}, nil)
	type in struct {
		City string `json:"city" jsonschema:"the city"`
	}
	type out struct {
		City string  `json:"city"`
		Temp float64 `json:"temp"`
	}
	mcp.AddTool(other, &mcp.Tool{Name: "forecast", Description: "Returns the weather of tomorrow."},
		func(_ context.Context, _ *mcp.CallToolRequest, args in) (*mcp.CallToolResult, out, error) {
			if args.City != "Kyoto" {
				return nil, out{}, errors.New("no forecast for " + args.City)
			}
			return nil, out{City: args.City, Temp: 3.5}, nil
		})
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := other.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	weather, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer weather.Close()
	tools, err := MCPTools(ctx, weather, "weather_")
	if err != nil {
		t.Fatal(err)
	}
	cs := connectMCP(t, Config{ExecOptions: std(tools...)}, Server(ordersServer(newShop())))
	if got := value(t, cs, SearchTool, `import api
print(api.describe("weather_forecast"))
[h["name"] for h in api.search("weather")]`); got != "['weather_forecast']" {
		t.Errorf("search: %s", got)
	}
	if got := value(t, cs, ExecuteTool, `import api
f = api.weather_forecast(city="Kyoto")
try:
    api.weather_forecast(city="Oslo")
except api.ToolError as e:
    err = str(e)
f["temp"], err`); got != "(3.5, 'no forecast for Oslo')" {
		t.Errorf("execute: %s", got)
	}
}

// TestSessions checks that each MCP session has a Python session for search
// and one for execute, which close with it.
func TestSessions(t *testing.T) {
	h, err := newHandler(Config{ExecOptions: std()}, []Source{Server(ordersServer(newShop()))})
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan *codemode.Session, 4)
	h.closed = func(s *codemode.Session) { closed <- s }
	server := h.server(nil)
	ctx := context.Background()
	connectOne := func() *mcp.ClientSession {
		st, ct := mcp.NewInMemoryTransports()
		if _, err := server.Connect(ctx, st, nil); err != nil {
			t.Fatal(err)
		}
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
		if err != nil {
			t.Fatal(err)
		}
		return cs
	}
	a, b := connectOne(), connectOne()
	value(t, a, ExecuteTool, "x = 1")
	value(t, a, SearchTool, "y = 2")
	if got := value(t, a, ExecuteTool, "x, 'y' in globals()"); got != "(1, False)" {
		t.Errorf("the session of execute: %s", got)
	}
	if got := value(t, b, ExecuteTool, "'x' in globals()"); got != "False" {
		t.Errorf("another MCP session: %s", got)
	}
	a.Close()
	for range 2 {
		select {
		case <-closed:
		case <-time.After(10 * time.Second):
			t.Fatal("the Python sessions of a closed MCP session are open")
		}
	}
	b.Close()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("the Python session of the second MCP session is open")
	}
}

func TestErrors(t *testing.T) {
	if _, err := NewServer(Config{}); err == nil || !strings.Contains(err.Error(), "no unary or server-streaming RPC") {
		t.Errorf("no source: %v", err)
	}
	server := ordersServer(newShop())
	if _, err := NewServer(Config{}, Server(server), Server(server)); err == nil || !strings.Contains(err.Error(), "two sources have the RPC /orders.v1.OrderService/GetOrder") {
		t.Errorf("two sources: %v", err)
	}
	clash := orochi.Tool{Name: "call", Call: func(context.Context, string) (string, error) { return "", nil }}
	if _, err := NewServer(Config{ExecOptions: orochi.ExecOptions{Tools: []orochi.Tool{clash}}}, Server(server)); err == nil || !strings.Contains(err.Error(), "two tools are call") {
		t.Errorf("a function named call: %v", err)
	}
	client := connect.NewClient(connectinprocess.New(server))
	if _, err := Remote(client, files(t), "orders.v1.Order"); err == nil || !strings.Contains(err.Error(), "is not a service") {
		t.Errorf("Remote of a message: %v", err)
	}
}
