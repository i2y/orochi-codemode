# Microsoft Agent Framework

The [Microsoft Agent Framework for Go](https://github.com/microsoft/agent-framework-go) builds agents on the models of several providers. The package `github.com/i2y/orochi-codemode/agentframework` gives them Code Mode: `CodeMode` returns a middleware of the agent, which gives each run the tool `run_python`, whose programs call the tools.

```console
$ go get github.com/i2y/orochi-codemode/agentframework github.com/i2y/orochi
```

## From the tools of the agent

A `FuncTool`, such as `functool.New` makes:

```go
type orderID struct {
	ID int `json:"id" jsonschema:"The number of the order."`
}

var getOrder = functool.MustNew(
	functool.Config{Name: "get_order", Description: "Returns an order."},
	func(ctx context.Context, in orderID) (order, error) {
		return findOrder(ctx, in.ID)
	})
```

Give the tools to `CodeMode`, and the middleware to the agent, in `agent.Config.Middlewares` or with `agent.WithMiddleware`, in place of the tools:

```go
mw, err := agentframework.CodeMode([]tool.Tool{getOrder}, codemode.Config{
	ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS},
})
if err != nil {
	log.Fatal(err)
}
// anthropic.NewClient reads ANTHROPIC_API_KEY.
a := anthropicprovider.NewAgent(anthropic.NewClient(), anthropicprovider.AgentConfig{
	Model:        "claude-sonnet-5-5",
	Instructions: "Answer with a program in run_python.",
	Config:       agent.Config{Middlewares: []agent.Middleware{mw}},
})
resp, err := a.RunText(ctx, "What is the total of the open orders 1 to 3?").Collect()
if err != nil {
	log.Fatal(err)
}
fmt.Println(resp)
```

## From an Executor

`NewTool` returns a `tool.FuncTool`, for the `Tools` of the agent:

```go
opts := orochi.ExecOptions{Stdlib: stdlib.FS, Tools: []orochi.Tool{lookupOrder}}
e, err := orochi.NewExecutor(opts)
if err != nil {
	log.Fatal(err)
}
defer e.Close()

runPython, err := agentframework.NewTool(e, codemode.Options{
	Description: codemode.Describe(opts.ToolModule, opts.Tools),
})
if err != nil {
	log.Fatal(err)
}
a := anthropicprovider.NewAgent(anthropic.NewClient(), anthropicprovider.AgentConfig{
	Model:        "claude-sonnet-5-5",
	Instructions: "Answer with a program in run_python.",
	Config:       agent.Config{Tools: []tool.Tool{runPython}},
})
```

## Sessions

Each run of the agent has a Session of its own, which closes when the run ends or fails. The names that a program defines stay for the next programs of the run, and no other run sees them. With `NewTool`, the Executor is the session.

## Good to know

- **Only `FuncTool`s** run in this process, so `CodeMode` refuses other tools, such as those that only the caller of the agent runs.
- **Approval.** A tool that requires approval is refused by `CodeMode`, as a program cannot stop to ask a person for it: give it to the agent.
