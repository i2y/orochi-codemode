# orochi-codemode

[![Go Reference](https://pkg.go.dev/badge/github.com/i2y/orochi-codemode.svg)](https://pkg.go.dev/github.com/i2y/orochi-codemode)
[![Documentation](https://img.shields.io/badge/docs-i2y.github.io%2Forochi--codemode-blue)](https://i2y.github.io/orochi-codemode/)

Code Mode for Go agents, with [orochi](https://github.com/i2y/orochi), a Python 3.15 interpreter in pure Go.

An agent framework gives a model tools, and the model calls them one at a time: each call is a round trip, and each result goes into the context of the model. In Code Mode, the model writes one Python program that calls the tools as functions. orochi runs the program in your process, under its sandbox, and only what the program returns goes back to the model.

The documentation is at https://i2y.github.io/orochi-codemode/: how to install, guides to Code Mode, tools, Executors, sessions and limits, a page for each framework, Connect services, and the Go API.

This repository fits Code Mode to each framework of orochi's [guide to agent frameworks](https://i2y.github.io/orochi/guide/frameworks/), and to Charm's Fantasy, in two ways, and gives it to [connect-go](https://github.com/connectrpc/connect-go) services, as an MCP server: see [Server side](#server-side-connect-services).

- `NewTool` makes a tool of the framework from an `orochi.Executor`. The program calls the Go functions of the Executor's `ExecOptions.Tools`.
- `CodeMode` makes the tool from the tools that the agent already has. The program calls them in place of the model.

| Framework | Package | `CodeMode` takes | `CodeMode` gives |
|---|---|---|---|
| [Eino](https://github.com/cloudwego/eino) | `github.com/i2y/orochi-codemode/eino` | the tools of a `compose.ToolsNodeConfig` | a middleware of the agent |
| [ADK Go](https://github.com/google/adk-go) (v2) | `github.com/i2y/orochi-codemode/adk` | function tools, such as `functiontool.New` makes | a `Toolset`, with a `Plugin` for the runner |
| [Genkit Go](https://github.com/firebase/genkit) | `github.com/i2y/orochi-codemode/genkitgo` | `ai.Tool` | an `ai.Tool` and a `codemode.Session` |
| [Microsoft Agent Framework](https://github.com/microsoft/agent-framework-go) | `github.com/i2y/orochi-codemode/agentframework` | `tool.FuncTool` | a middleware of the agent |
| [LangChainGo](https://github.com/tmc/langchaingo) | `github.com/i2y/orochi-codemode/langchaingo` | `tools.Tool` | a `tools.Tool` and a `codemode.Session` |
| [Fantasy](https://github.com/charmbracelet/fantasy) | `github.com/i2y/orochi-codemode/charmfantasy` | `fantasy.AgentTool`, and the model and options of the agent | a `fantasy.Agent` |
| [Anthropic SDK](https://github.com/anthropics/anthropic-sdk-go) | `github.com/i2y/orochi-codemode/anthropicsdk` | `anthropic.BetaTool`, as the SDK's tool runner runs | a `CodeTool` and a `codemode.Session` |
| [OpenAI SDK](https://github.com/openai/openai-go) | `github.com/i2y/orochi-codemode/openaisdk` | (none: the SDK has no tool type that holds a Go function) | |

Each package is a Go module of its own, so that a program gets only the framework that it uses. The root package, `github.com/i2y/orochi-codemode`, has what they share.

## From an Executor

The Go functions are the `Tools` of the Executor, as in orochi's guide. With ADK Go:

```go
opts := orochi.ExecOptions{Stdlib: stdlib.FS, Tools: []orochi.Tool{lookupOrder}}
e, err := orochi.NewExecutor(opts)
if err != nil {
	log.Fatal(err)
}
defer e.Close()

runPython, err := adk.NewTool(e, codemode.Options{
	Description: codemode.Describe(opts.ToolModule, opts.Tools),
})
if err != nil {
	log.Fatal(err)
}
a, err := llmagent.New(llmagent.Config{
	Name: "orders", Model: m, Tools: []tool.Tool{runPython},
})
```

`codemode.Describe` tells the model what a program can do, and lists the functions that it can import from `tools`. Without a `Description`, the tool describes a program with no functions.

## From the tools of the agent

`CodeMode` turns each tool into a Python function, whose signature comes from the JSON Schema of the tool's arguments. With ADK Go, it gives the agent a `Toolset`, and the runner its `Plugin`:

```go
codeMode, err := adk.CodeMode([]tool.Tool{getOrder, remember}, codemode.Config{
	ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS},
})
if err != nil {
	log.Fatal(err)
}
a, err := llmagent.New(llmagent.Config{
	Name: "orders", Model: m, Toolsets: []tool.Toolset{codeMode},
})
if err != nil {
	log.Fatal(err)
}
r, err := runner.New(runner.Config{
	AppName: "orders", Agent: a, SessionService: session.InMemoryService(),
	PluginConfig: runner.PluginConfig{Plugins: []*plugin.Plugin{codeMode.Plugin()}},
})
```

The model sees one tool, `run_python`, whose description lists the functions:

```
get_order(id: int)
    Returns an order.
    id: The number of the order.

remember(key: str, value: str)
    Keeps a note in the session.
```

and it can send a program such as:

```python
import tools
total = sum(tools.get_order(id=i)["total"] for i in (1, 2, 3))
tools.remember(key="total", value=str(total))
total
```

One call of `run_python` made four calls of the tools, and only the total went back to the model. A tool that fails raises `tools.ToolError` in the program, which can go on.

In the Microsoft Agent Framework, `CodeMode` returns a middleware of the agent, for `agent.Config.Middlewares`, which gives each run of the agent the tool.

Fantasy has no middleware, and an agent of Fantasy takes no tools once it is made, so `CodeMode` makes the agent, from the model and the options of `fantasy.NewAgent`. Its `Generate` and `Stream` give each run the tool. The package is `charmfantasy`, so that a program imports it beside `charm.land/fantasy`:

```go
agent, err := charmfantasy.CodeMode(model, []fantasy.AgentTool{getOrder, remember}, codemode.Config{
	ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS},
}, fantasy.WithSystemPrompt(prompt))
if err != nil {
	log.Fatal(err)
}
result, err := agent.Generate(ctx, fantasy.AgentCall{Prompt: question})
```

In Eino, `CodeMode` returns a middleware of the agent too, and the calls of a program go through a `compose.ToolsNode`, so that the callbacks, the middleware and the handlers of the agent see them:

```go
mw, err := eino.CodeMode(ctx, &eino.Config{
	ToolsNodeConfig: compose.ToolsNodeConfig{Tools: tools},
	ExecOptions:     orochi.ExecOptions{Stdlib: stdlib.FS},
})
agent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
	// ...
	Handlers: []adk.ChatModelAgentMiddleware{mw},
})
```

## What the model gets back

The tool answers with orochi's `Result` in JSON: what the program printed, the value of its last expression, and, when it failed, the exception with its traceback or the limit that stopped it.

```json
{"stop":"finished","stdout":"","stderr":"","value":"600","duration_ns":465917,
 "steps":0,"tool_calls":4,"result_size":86,"process_memory":27872912}
```

What goes wrong in a program is an answer for the model, which can send a program that works. An error of the tool, which ends the run of most agents, is only for a context that ended and for an Executor that cannot run code.

## Sessions

The names that a program defines stay for the next program of the same session.

- With `NewTool`, the Executor is the session.
- In Eino, the Microsoft Agent Framework and Fantasy, each run of the agent has a Session of its own, and in ADK Go each invocation of the runner. The Session closes when the run ends or fails, and no other run sees its names, even when one agent serves many conversations.
- In Genkit Go, LangChainGo and the Anthropic SDK, `CodeMode` returns a `codemode.Session` beside the tool. The programs of all the calls of the tool share it, so give each conversation a tool of its own, and close the Session when the conversation ends.

A Session starts its Executor at its first program.

## What a program cannot call

A program cannot stop to wait for a person, or for a long task. `CodeMode` refuses, or the program gets `tools.ToolError` for:

- a tool that requires approval or confirmation, or that interrupts the agent: give it to the agent itself;
- a long-running tool of ADK Go;
- a tool that returns more than text, such as an enhanced tool of Eino, a multipart tool of Genkit Go, or a tool of Fantasy that returns an image or other media;
- a tool that only the caller of the agent runs.

A tool that acts on the agent, such as by a transfer to another agent, does so once the program has ended. Give such tools to the agent itself. A tool of Fantasy that ends the turn (`StopTurn`) also ends it once the program has ended, and the program can call no more tools after it.

## Server side: Connect services

The module `github.com/i2y/orochi-codemode/connectgo` gives Code Mode to an API that you serve, for any agent that speaks MCP. A connect-go v2 server gets an MCP server with two tools: `search` runs a program that reads the API, and `execute` a program that calls its RPCs, which run in your process, through the interceptors of the server.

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
```

The API can take in services that others serve. `connectgo.Remote` adds the RPCs of other Connect, gRPC or gRPC-Web services, from their descriptors alone; `connectgo.OpenAPI` the operations of REST APIs, from their OpenAPI documents or a catalog that lists them, in the form of [mcpizer](https://github.com/i2y/mcpizer)'s; and `connectgo.MCPTools` the tools of other MCP servers, as functions of the programs. One program of `execute` calls them all, through the module `api`, which is imported already:

```python
orders = api.call("/orders.v1.OrderService/ListOrders", customer="ann")["orders"]
c = api.call("/customers.v1.CustomerService/GetCustomer", name="ann")
{"city": c["city"], "spent": sum(o["total"] for o in orders)}
```

The calls to your server carry the `Authorization` header of the MCP request, so that its interceptors check the caller; the calls to the services of others carry the credentials of their own clients, and those to REST APIs the headers that the catalog gives them. See [Connect services](https://i2y.github.io/orochi-codemode/server/connect/) in the documentation.

## The sandbox and the limits

The program runs under orochi's sandbox. When `ExecOptions.Sandbox` is nil, it reaches no file, no host and no process; its tools are all that it reaches. `ExecOptions.Limits` bounds its time, steps, output and tool calls. A `codemode.Session` keeps the output to 32 KiB unless `Limits.MaxOutput` says otherwise, as the output goes into the context of the model.

## The standard library

Give the programs the standard library with `ExecOptions.Stdlib`, such as `stdlib.FS`. These packages do not import it themselves, so that a program can embed a smaller one, made with orochi's `cmd/orochi-stdlib`.

## Tests

Each module has tests that need no API key: they call the tools the way the framework does, most with a scripted model.

```sh
for mod in $(find . -name go.mod -not -path './.git/*' | sort); do
  (cd "$(dirname "$mod")" && go test ./...) || break
done
```

## License

MIT
