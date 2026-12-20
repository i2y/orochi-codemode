# Connect services

The other pages give Code Mode to an agent that you build. The package `github.com/i2y/orochi-codemode/connectgo` gives it to an API that you serve, for any agent that speaks MCP. A [connect-go](https://github.com/connectrpc/connect-go) v2 server, with its interceptors, gets an MCP server with two tools:

- `search` runs a program that reads the API: the RPCs, their messages and enums, and their comments.
- `execute` runs a program that calls the RPCs, and only what the program returns goes back to the model.

The model does not get a tool for each RPC, whose schemas would fill its context. It gets the two tools, and finds what it needs with a program.

```console
$ go get github.com/i2y/orochi-codemode/connectgo github.com/i2y/orochi
```

The package is not named `connect`, so that a program imports it beside `connectrpc.com/connect/v2`.

## Beside the server

`connectgo.Server` makes a source of the RPCs of a `connect.Server`, and `NewHandler` the MCP endpoint, over streamable HTTP:

```go
server := connect.NewServer(auth)
ordersv1connect.RegisterOrderServiceHandler(server, shop)

mux := http.NewServeMux()
connecthttp.Mount(mux, server) // Connect, gRPC and gRPC-Web, as before
mcpHandler, err := connectgo.NewHandler(connectgo.Config{
	ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS},
}, connectgo.Server(server))
if err != nil {
	log.Fatal(err)
}
mux.Handle("/mcp", mcpHandler) // Code Mode
log.Fatal(http.ListenAndServe(":8080", mux))
```

The calls of a program run in this process, through the interceptors of the server, as calls over the network do. Register the handlers before `connectgo.Server`: the source has the RPCs that the server has at that call.

To serve MCP another way, such as over stdio, `NewServer` returns the `*mcp.Server` of the official MCP SDK for Go, without the HTTP handler.

## What the model sees

The description of `search` lists the services and their RPCs, with the first line of their comments. Above 40 RPCs, it lists only the services. With the orders of a shop and the customers of another team:

```text
The API has 2 services with 6 RPCs.

orders.v1.OrderService: OrderService keeps the orders of a shop.
- /orders.v1.OrderService/GetOrder: GetOrder returns an order.
- /orders.v1.OrderService/ListOrders: ListOrders lists the orders of a customer, the newest first.
- /orders.v1.OrderService/CancelOrder: CancelOrder cancels an open order.
- /orders.v1.OrderService/WatchOrders: WatchOrders streams the orders of a customer.
- /orders.v1.OrderService/GetTotals: GetTotals sums the orders.

customers.v1.CustomerService: CustomerService keeps the customers, and another team serves it.
- /customers.v1.CustomerService/GetCustomer: GetCustomer returns a customer.
```

A program reads the rest from the module `api`:

=== "search"

    `api.search` finds the RPCs and the functions whose name, comments or request fields have every word:

    ```python
    import api
    for h in api.search("customer"):
        print(h["name"], "-", h["doc"])
    ```

    ```text
    /orders.v1.OrderService/ListOrders - ListOrders lists the orders of a customer, the newest first.
    /orders.v1.OrderService/WatchOrders - WatchOrders streams the orders of a customer.
    /customers.v1.CustomerService/GetCustomer - GetCustomer returns a customer.
    ```

=== "describe"

    `api.describe` writes an RPC in Python: how to call it, and the messages and enums of its request and response as `TypedDict`s and `Literal`s:

    ```python
    print(api.describe("/orders.v1.OrderService/ListOrders"))
    ```

    ```python
    # ListOrders lists the orders of a customer, the newest first.
    # Unary, no side effects.
    api.call("/orders.v1.OrderService/ListOrders", ListOrdersRequest) -> ListOrdersResponse

    class ListOrdersRequest(TypedDict):  # orders.v1.ListOrdersRequest
        customer: str  # The name of the customer.
        status: Status  # Only the orders in this status, when it is set.

    class ListOrdersResponse(TypedDict):  # orders.v1.ListOrdersResponse
        orders: list[Order]

    # Status is the status of an order.
    Status = Literal[  # orders.v1.Status
        "STATUS_UNSPECIFIED",
        "STATUS_OPEN",  # The order waits to be shipped.
        "STATUS_SHIPPED",  # The order left the shop.
        "STATUS_CANCELLED",  # The order was cancelled.
    ]

    # Order is an order of a customer.
    class Order(TypedDict):  # orders.v1.Order
        id: int  # The number of the order.
        customer: str  # The name of the customer.
        total: int  # The total, in yen.
        status: Status
        created: str | None  # an RFC 3339 time, such as 2026-01-02T15:04:05Z. When the order was placed.
        items: list[Item]

    # Item is a line of an order.
    class Item(TypedDict):  # orders.v1.Item
        sku: str
        quantity: int
    ```

=== "execute"

    A program of `execute` calls the RPCs of both services, and returns only the answer:

    ```python
    import api
    orders = api.call("/orders.v1.OrderService/ListOrders", customer="ann")["orders"]
    c = api.call("/customers.v1.CustomerService/GetCustomer", name="ann")
    {"city": c["city"], "spent": sum(o["total"] for o in orders)}
    ```

    ```json
    {"stop":"finished","stdout":"","stderr":"","value":"{'city': 'Kyoto', 'spent': 9000004200}",
     "duration_ns":465333,"steps":0,"tool_calls":2,"result_size":301,"process_memory":38630504}
    ```

`api.spec()` returns the whole API as a dict, for a program that walks it. `search` is annotated as read-only, and its programs have no `api.call`: they read the API and cannot call it, so that a client may run them without asking.

## Requests and responses

A program sends a request as a dict, or its fields as keywords, and gets the response in the JSON form of Protobuf, made for a program:

- The fields have their names in the `.proto`, and every field is there: a message that is not set is `None`, and only an unset field of a `oneof`, or an unset `optional` field, is left out.
- 64-bit integers are ints, not the strs of the JSON form, so that `sum` works. Enums are the names of their values, timestamps strs in RFC 3339, durations strs such as `"1.5s"`, and bytes base64.
- A field that the request does not have is an error, which names the field and points to `describe`.
- A server-streaming RPC returns a list of its responses, until the stream ends, or the first `n` with `limit=n`. Without a limit, a stream of more than 1000 messages (`Config.MaxMessages`) is an error, so that a stream that does not end fails instead of filling the memory. The time limit of the program bounds a stream that sends nothing.
- An RPC that fails raises `api.ToolError`, whose message is the code and the message of the error, then its details in JSON, if it has some. A program can catch it and go on.

A failed RPC that the program does not catch ends the program, and the tool says that its result is an error. Shortened:

```json
{"stop":"exception","stdout":"","stderr":"","exception":{"type":"api.ToolError",
 "message":"failed_precondition: order 2 is STATUS_SHIPPED", ...}, ...}
```

## Who calls

Each call of a program to the RPCs of `connectgo.Server` carries the `Authorization` header of the MCP request, so that the interceptors of the server check the caller as for a call over the network. `connectgo.FromProgram` tells them that the call came from a program:

```go
// auth lets in the calls with a valid token, from a program or not.
func auth(next connect.ServerFunc) connect.ServerFunc {
	return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
		info, _ := connect.CallInfoForServerContext(ctx)
		user, err := verify(info.RequestHeader().Get("Authorization"))
		if err != nil {
			return connect.NewError(connect.CodeUnauthenticated, err.Error())
		}
		if connectgo.FromProgram(ctx) {
			log.Printf("%s calls %s from a program", user, spec.Procedure)
		}
		return next(ctx, spec, stream)
	}
}
```

The `Header` of a `Source` names the headers that its calls carry: set it for other headers, such as a cookie.

The interceptors check each call, but not the MCP endpoint itself, where a client opens sessions and reads the API with `search`. Put the same authentication in front of `/mcp` when the API should be private, as a middleware of the handler, and the MCP SDK's `auth.RequireBearerToken` is one.

## APIs that others serve

Code Mode is worth more when one program can call every API that the answer needs, not only those of your server. Besides the RPCs of `connectgo.Server`, an MCP server can have:

- the RPCs of services that others serve, by Connect, gRPC or gRPC-Web, with `connectgo.Remote`;
- Go functions, with `ExecOptions.Tools`, such as for a REST API;
- the tools of other MCP servers, with `connectgo.MCPTools`.

`search` finds them all, and one program of `execute` can call them all.

### Other Connect and gRPC services

`connectgo.Remote` makes a source of services that a `connect.Client` calls, over `connecthttp.NewTransport`. It takes their descriptors, from an image that buf build writes, or from `protoregistry.GlobalFiles` when the binary has their generated code. A program can call a service with no generated code at all, from its image alone.

The MCP request's `Authorization` is for your server, and does not go to theirs. Give the client the credentials of the service, such as in its HTTP client:

```go
// bearer gives each request of an HTTP client a token.
type bearer struct{ token string }

func (b bearer) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(req)
}
```

```go
billingHTTP := &http.Client{Transport: bearer{os.Getenv("BILLING_TOKEN")}}
billing, err := connectgo.Remote(
	connect.NewClient(connecthttp.NewTransport(billingHTTP, "https://billing.example.com")),
	files, "acme.billing.v1.BillingService")
if err != nil {
	log.Fatal(err)
}
mcpHandler, err := connectgo.NewHandler(connectgo.Config{
	ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS},
	Files:       files,
}, connectgo.Server(server), billing)
```

`connecthttp.WithGRPC()` and `connecthttp.WithGRPCWeb()` make the transport speak gRPC or gRPC-Web. Two sources cannot have the same procedure.

### Go functions and other MCP servers

The tools of `ExecOptions.Tools` are functions of the programs of `execute`, beside `api.call`. `codemode.Tool` makes one from a Go function and the JSON Schema of its arguments, as the [guide to tools](../guide/tools.md) shows. `connectgo.MCPTools` makes them from the tools of another MCP server:

```go
client := mcp.NewClient(&mcp.Implementation{Name: "shop"}, nil)
weather, err := client.Connect(ctx, &mcp.StreamableClientTransport{
	Endpoint: "https://weather.example.com/mcp",
}, nil)
if err != nil {
	log.Fatal(err)
}
defer weather.Close()
tools, err := connectgo.MCPTools(ctx, weather, "weather_")
if err != nil {
	log.Fatal(err)
}
mcpHandler, err := connectgo.NewHandler(connectgo.Config{
	ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS, Tools: tools},
}, connectgo.Server(server))
```

A program calls the tool `forecast` as `api.weather_forecast(city="Kyoto")`, and gets its structured content as a dict, or its text. A tool that fails raises `api.ToolError`. A tool that is not read-only, by its annotations, runs alone, with no other call of the program at the same time.

The programs of `search` find the functions and read their signatures, but cannot call them.

## Comments for the model

The descriptors of generated code have no comments: protoc-gen-go leaves them out. Give `Config.Files` the descriptors of an image that buf build writes, which has them, and `search` and `describe` give the model the comments of the RPCs, messages, fields and enums:

```go
//go:embed api.binpb
var image []byte // buf build -o api.binpb
```

```go
files, err := connectgo.FilesFromSet(image)
if err != nil {
	log.Fatal(err)
}
mcpHandler, err := connectgo.NewHandler(connectgo.Config{
	ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS},
	Files:       files,
}, connectgo.Server(server))
```

`protoc --include_source_info -o` writes such a set too.

## Sessions

Each MCP session has two Python sessions of its own, one for `search` and one for `execute`. The names that a program defines stay for the next programs of the same tool and MCP session, and no other session sees them. The Python sessions start at their first program, and close with the MCP session. The handler of `NewHandler` closes an MCP session that receives no request for 30 minutes (`Config.SessionTimeout`).

A Python session takes some megabytes, so let only the clients that should use the API open MCP sessions.

## What the programs cannot call

The programs see the unary and server-streaming RPCs whose `Schema` is a Protobuf method, as generated code registers them. They do not see client-streaming and bidirectional RPCs, which a program could not hold open. Take the `Specs` of a source away to hide more RPCs.

## The sandbox and the limits

The programs run under orochi's sandbox, as on the other pages: when `ExecOptions.Sandbox` is nil, they reach no file, no host and no process, and the API is all that they reach. `ExecOptions.Limits` bounds their time, steps, output and calls, and the output is kept to 32 KiB unless `Limits.MaxOutput` says otherwise. See [The sandbox and the limits](../guide/limits.md).
