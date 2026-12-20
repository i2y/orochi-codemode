# Eino

[Eino](https://github.com/cloudwego/eino) is ByteDance's framework for LLM applications in Go. The package `github.com/i2y/orochi-codemode/eino` gives its agents Code Mode: `CodeMode` returns a middleware of the agent, which gives each run the tool `run_python`, whose programs call the tools of a `compose.ToolsNodeConfig`.

```console
$ go get github.com/i2y/orochi-codemode/eino github.com/i2y/orochi
```

## From the tools of the agent

A tool of Eino, such as `utils.InferTool` makes, whose parameter has a description:

```go
type orderID struct {
	ID int `json:"id" jsonschema:"description=The number of the order."`
}

func newGetOrder() (tool.InvokableTool, error) {
	return utils.InferTool("get_order", "Returns an order.",
		func(ctx context.Context, in orderID) (order, error) {
			return findOrder(ctx, in.ID)
		})
}
```

Give the tools to `CodeMode`, in place of the `ToolsConfig` of the agent, and the middleware to the agent, in its `Handlers`:

```go
getOrder, err := newGetOrder()
if err != nil {
	log.Fatal(err)
}
mw, err := eino.CodeMode(ctx, &eino.Config{
	ToolsNodeConfig: compose.ToolsNodeConfig{Tools: []tool.BaseTool{getOrder}},
	ExecOptions:     orochi.ExecOptions{Stdlib: stdlib.FS},
})
if err != nil {
	log.Fatal(err)
}
agent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
	Name:        "orders",
	Description: "Answers questions about orders.",
	Instruction: "Answer with a program in run_python.",
	Model:       model,
	Handlers:    []adk.ChatModelAgentMiddleware{mw},
})
if err != nil {
	log.Fatal(err)
}
events := adk.NewRunner(ctx, adk.RunnerConfig{Agent: agent}).
	Query(ctx, "What is the total of the open orders 1 to 3?")
for {
	event, ok := events.Next()
	if !ok {
		break
	}
	if event.Err != nil {
		log.Fatal(event.Err)
	}
	if event.Output == nil || event.Output.MessageOutput == nil {
		continue
	}
	if mv := event.Output.MessageOutput; mv.Role == schema.Assistant {
		fmt.Println(mv.Message.Content)
	}
}
```

The model sees `run_python`, and not `get_order`, which the programs call.

`Config` has:

- `ToolsNodeConfig`: the `Tools` that the programs call, and what applies to each of their calls, as in the `ToolsConfig` of an agent, such as `ToolCallMiddlewares` and `ExecuteSequentially`.
- `Handlers`: the handlers of the agent whose `Wrap...ToolCall` methods apply to the calls of the programs.
- `Options`: the name and description of the tool.
- `ExecOptions`: the sandbox, limits, standard library and backend of the programs.

`TypedCodeMode` is `CodeMode` for an agent of either message type, such as one of `*schema.AgenticMessage`.

## From an Executor

`NewTool` returns a `tool.InvokableTool`, for the `ToolsConfig` of the agent:

```go
opts := orochi.ExecOptions{Stdlib: stdlib.FS, Tools: []orochi.Tool{lookupOrder}}
e, err := orochi.NewExecutor(opts)
if err != nil {
	log.Fatal(err)
}
defer e.Close()

runPython := eino.NewTool(e, codemode.Options{
	Description: codemode.Describe(opts.ToolModule, opts.Tools),
})
agent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
	Name:        "orders",
	Description: "Answers questions about orders.",
	Instruction: "Answer with a program in run_python.",
	Model:       model,
	ToolsConfig: adk.ToolsConfig{
		ToolsNodeConfig: compose.ToolsNodeConfig{Tools: []tool.BaseTool{runPython}},
	},
})
if err != nil {
	log.Fatal(err)
}
```

## Sessions

Each run of the agent has a Session of its own, which closes when the run ends. No run sees the names that the programs of another define. With `NewTool`, the Executor is the session.

## Callbacks and middleware

Each call that a program makes goes through a `compose.ToolsNode`, as the calls of a model do, so Eino's callbacks see it without more configuration. The ID of such a call is the ID of the call of `run_python`, a slash and a number, such as `call_0/2`.

The middleware of the agent does not see the calls, as an agent does not tell its handlers about one another. Put middleware that logs, counts or refuses tool calls in `Config` too, in `ToolCallMiddlewares` or `Handlers`, or the programs go around it.

The calls are made with `Invoke`. For a tool that is both an `InvokableTool` and a `StreamableTool`, a middleware applies its invokable part.

## Good to know

- **Interrupts.** A tool or a middleware that interrupts the agent, such as to ask a person for approval, cannot do so in the middle of a program: the call fails there. Give such tools to the agent itself, and those that end the agent or transfer to another.
- **Enhanced tools,** whose results are more than text, are refused by `CodeMode`: give them to the agent.
- **`ExecuteSequentially`** makes the calls of a program with threads wait for one another.
- A `Config` without `Tools` is an error: use `NewTool` for a program with Go functions only.
