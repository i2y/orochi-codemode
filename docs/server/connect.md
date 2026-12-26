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

A program reads the rest from the module `api`, which is imported already:

=== "search"

    `api.search` finds the RPCs and the functions whose name, comments or request fields have every word, with the first paragraph of their comments:

    ```python
    for h in api.search("customer"):
        print(h["name"], "-", h["doc"])
    ```

    ```text
    /customers.v1.CustomerService/GetCustomer - GetCustomer returns a customer.
    /orders.v1.OrderService/WatchOrders - WatchOrders streams the orders of a customer.
    /orders.v1.OrderService/ListOrders - ListOrders lists the orders of a customer, the newest first.
    ```

    The best matches come first: those with the most of the words in their name and that first paragraph, and of these the shortest. `api.search` returns at most 20 of them; `limit=n` returns `n`, and `limit=None` all.

    The first 3 have `call` too, how a program calls them, in a line: the parameters with their types and defaults, and the keys of the response. `...` is the default of a parameter that can be left out and has no other. It often saves the program a `describe`:

    ```python
    print(api.search("customer", limit=1)[0]["call"])
    print(api.search("list orders", limit=1)[0]["call"])
    ```

    ```text
    api.call("/customers.v1.CustomerService/GetCustomer", name: str = ...) -> {name, city, points}
    api.call("/orders.v1.OrderService/ListOrders", customer: str = ..., status: Status = ...) -> {orders}
    ```

=== "describe"

    `api.describe` writes an RPC in Python, with the comments and the types that `call` leaves out: how to call it, and the messages and enums of its request and response as `TypedDict`s and `Literal`s:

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

    The types of the request are all there. Of those of the response, `api.describe` writes the nearest, and when these have 2000 bytes it only names the others, in a comment at the end. It takes their names too, such as `api.describe("Item")`.

=== "execute"

    A program of `execute` calls the RPCs of both services, and returns only the answer:

    ```python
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
- the operations of REST APIs, from their OpenAPI documents, or from a catalog that lists them, with `connectgo.OpenAPI`;
- Go functions, with `ExecOptions.Tools`;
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

### REST APIs from OpenAPI

`connectgo.OpenAPI` makes a source of the operations of REST APIs, from their OpenAPI documents: OpenAPI 3.0, 3.1 or 3.2, or Swagger 2.0, in JSON or YAML. It reads the documents when it is called, with the documents that they refer to, and the programs call the operations over HTTP.

A catalog lists the documents. `connectgo.ReadCatalog` reads one, in YAML or JSON, in the form of the `schema_sources` of [mcpizer](https://github.com/i2y/mcpizer), which makes an MCP tool of each operation:

```yaml
schema_sources:
  - https://petstore3.swagger.io/api/v3/openapi.json
  - url: github://acme/specs/billing.yaml@v2
    name: billing
    server: https://billing.acme.example/v2
    headers:
      Authorization: Bearer ${BILLING_TOKEN}
  - url: https://helpdesk.acme.example
    server: https://helpdesk.acme.example/v1
    headers:
      Authorization: Bearer ${HELPDESK_TOKEN}
```

```go
catalog, err := os.ReadFile("apis.yaml")
if err != nil {
	log.Fatal(err)
}
apis, err := connectgo.ReadCatalog(catalog)
if err != nil {
	log.Fatal(err)
}
rest, err := connectgo.OpenAPI(ctx, apis...)
if err != nil {
	log.Fatal(err)
}
mcpHandler, err := connectgo.NewHandler(connectgo.Config{
	ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS},
}, connectgo.Server(server), rest)
```

An entry is the location of a document, or a mapping with these keys:

| Key | What it is | When it is not set |
| --- | --- | --- |
| `url` | An http or https URL, a file, or `github://owner/repo/path[@ref]`, a file of a public repository on GitHub. | An error |
| `name` | The first part of the names of the operations, such as `billing` in `billing.listInvoices`: letters, digits and `_`. | The title of the document, in snake case |
| `server` | The base URL of the calls. | The first server of the document, with the defaults of its variables, resolved against the URL of the document |
| `headers` | Headers that each call carries, such as a credential of the API. | None |

`${NAME}` in a value is the environment variable `NAME`, so that the catalog holds no secret; one that is not set is an error. A URL that is not a document, such as `https://helpdesk.acme.example`, is looked at for one at the paths where frameworks serve theirs: `/openapi.json`, `/v3/api-docs`, `/swagger.json` and others. An entry of a gRPC service, which mcpizer takes too, is an error: give those with `connectgo.Remote`.

Without a catalog, `connectgo.API` gives a document the same way, and its `Document` field takes the document itself, such as one that the binary embeds:

```go
helpdesk, err := connectgo.OpenAPI(ctx, connectgo.API{
	Name:     "helpdesk",
	Location: "https://helpdesk.example.com",
	Header:   http.Header{"Authorization": {"Bearer " + os.Getenv("HELPDESK_TOKEN")}},
})
if err != nil {
	log.Fatal(err)
}
```

The description of `search` lists the operations beside the RPCs, by their names. The name of an operation is its API and its `operationId`; an operation with no `operationId`, or whose `operationId` another operation of its API has, is named by its method and path. Above 40 RPCs and operations, the description lists only the services and the APIs. Beside the orders of the shop:

```text
The API has 1 service with 5 RPCs, and 1 REST API with 7 operations.

orders.v1.OrderService: OrderService keeps the orders of a shop.
- /orders.v1.OrderService/GetOrder: GetOrder returns an order.
- /orders.v1.OrderService/ListOrders: ListOrders lists the orders of a customer, the newest first.
- /orders.v1.OrderService/CancelOrder: CancelOrder cancels an open order.
- /orders.v1.OrderService/WatchOrders: WatchOrders streams the orders of a customer.
- /orders.v1.OrderService/GetTotals: GetTotals sums the orders.

helpdesk: Help Desk, REST at https://helpdesk.example.com/v1
- helpdesk.health (GET /health)
- helpdesk.taggedTickets (GET /tags/{tag}): The numbers of the tickets with a tag
- helpdesk.listTickets (GET /tickets): List the tickets
- helpdesk.openTicket (POST /tickets): Open a ticket
- helpdesk.getTicket (GET /tickets/{id}): Get a ticket
- helpdesk.closeTicket (DELETE /tickets/{id}): Close a ticket
- helpdesk.POST /tickets/{id}/notes: Add a note to a ticket
```

`api.describe` writes an operation as it writes an RPC: its parameters and its body are the fields of its request, and the schemas of the document are `TypedDict`s and `Literal`s. A type whose name another type of the API has, such as the `Status` of `orders.v1`, gets the name of its API in front:

```python
# List the tickets
#
# Returns the tickets, newest first.
# GET https://helpdesk.example.com/v1/tickets, no side effects.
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
```

`api.describe("helpdesk")` lists the operations of the API, each with its signature, and `api.spec()` has the APIs under `"apis"` and their types under `"schemas"`. One program of `execute` calls the help desk and the shop:

```python
out = []
for t in api.call("helpdesk.listTickets", status="open"):
    orders = api.call("/orders.v1.OrderService/ListOrders", customer=t["customer"]["name"])["orders"]
    out.append((t["id"], t["customer"]["name"], len(orders)))
out
```

```json
{"stop":"finished","stdout":"","stderr":"","value":"[(1, 'ann', 2), (2, 'bob', 1)]",
 "duration_ns":2767833,"steps":0,"tool_calls":3,"result_size":517,"process_memory":38507496}
```

A call of an operation takes its fields as an RPC does, in a dict or as keywords:

- The parameters in the path, the query, the headers and the cookies are fields by their names, and the body is the field `body`. A name that is not a Python identifier, such as the header `X-Request-ID`, is a key of the dict. A parameter whose name two places have gets its place after it, such as `id_path` and `id_query`.
- The values go as the document says: the styles of the parameters, such as `form` lists in the query or `deepObject`, and a body in JSON, as a form (`application/x-www-form-urlencoded`) or as text.
- The response is its JSON. A response that is not JSON is a str, in base64 when it is not UTF-8, and an empty one is `None`. A response larger than `Limits.MaxResultSize`, 64 MiB by default, is an error.
- A status other than 2xx raises `api.ToolError`, whose message is the status and the body, the first 4 KiB of it:

```json
{"stop":"exception","stdout":"","stderr":"","exception":{"type":"api.ToolError",
 "message":"HTTP 404 Not Found: {\"message\":\"no ticket 7\"}", ...}, ...}
```

The calls carry the headers of their API, and no header of the MCP request, whose credentials are for your server. To forward some, for an API that takes the credentials of your server, name them in the `Header` of the source, such as `rest.Header = []string{"Authorization"}`. The requests for a document carry the headers of its API only when they go to the origin of its `server`, so that a token does not go to GitHub, or to another host where a document is. A redirect to another origin carries none of these headers, for a call or for a document. A document from the network can refer to the documents of its own origin, but not to files or to other hosts, and the requests for them follow no redirect out of its origin, so that a document cannot have your server read a host of its choice, such as one of your private network.

The programs cannot call an operation whose body is neither JSON, a form nor text, such as `multipart/form-data`, and `describe` of its API says so at the end:

```python
# The programs cannot call these operations:
# - POST /upload: its body is multipart/form-data, which the programs cannot send
```

connectgo does not read the security schemes of a document, and does no OAuth flow: give the credentials in the headers of the API.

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

Each MCP session has two Python sessions of its own, one for `search` and one for `execute`. The names that a program defines stay for the next programs of the same tool and MCP session, and no other session sees them. The Python sessions start at their first program, with the module `api` imported, and close with the MCP session. The handler of `NewHandler` closes an MCP session that receives no request for 30 minutes (`Config.SessionTimeout`).

A Python session takes some megabytes, so let only the clients that should use the API open MCP sessions.

## What the programs cannot call

The programs see the unary and server-streaming RPCs whose `Schema` is a Protobuf method, as generated code registers them. They do not see client-streaming and bidirectional RPCs, which a program could not hold open. Take the `Specs` of a source away to hide more RPCs.

Of a REST API, they do not see an operation whose body they cannot send, which `describe` of the API names (see [REST APIs from OpenAPI](#rest-apis-from-openapi)).

## The sandbox and the limits

The programs run under orochi's sandbox, as on the other pages: when `ExecOptions.Sandbox` is nil, they reach no file, no host and no process, and the API is all that they reach. `ExecOptions.Limits` bounds their time, steps, output and calls, and the output is kept to 32 KiB unless `Limits.MaxOutput` says otherwise. See [The sandbox and the limits](../guide/limits.md).
