# ADK Go

[ADK Go](https://github.com/google/adk-go) is Google's Agent Development Kit for Go, v2. The package `github.com/i2y/orochi-codemode/adk` gives its agents Code Mode: `CodeMode` returns a `Toolset` for the agent, whose one tool is `run_python`, and a `Plugin` for the runner, which opens and closes the session of each invocation.

```console
$ go get github.com/i2y/orochi-codemode/adk github.com/i2y/orochi
```

## From the tools of the agent

A function tool, such as `functiontool.New` makes:

```go
type orderID struct {
	ID int `json:"id" jsonschema:"The number of the order."`
}

func newGetOrder() (tool.Tool, error) {
	cfg := functiontool.Config{Name: "get_order", Description: "Returns an order."}
	return functiontool.New(cfg, func(ctx agent.Context, in orderID) (order, error) {
		return findOrder(ctx, in.ID)
	})
}
```

Give the tools to `CodeMode`, the `Toolset` to the agent, in place of the tools, and its `Plugin` to the runner:

```go
getOrder, err := newGetOrder()
if err != nil {
	log.Fatal(err)
}
codeMode, err := adk.CodeMode([]tool.Tool{getOrder}, codemode.Config{
	ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS},
})
if err != nil {
	log.Fatal(err)
}
a, err := llmagent.New(llmagent.Config{
	Name:        "orders",
	Instruction: "Answer with a program in run_python.",
	Model:       m,
	Toolsets:    []tool.Toolset{codeMode},
})
if err != nil {
	log.Fatal(err)
}
r, err := runner.New(runner.Config{
	AppName:           "orders",
	Agent:             a,
	SessionService:    session.InMemoryService(),
	AutoCreateSession: true,
	PluginConfig:      runner.PluginConfig{Plugins: []*plugin.Plugin{codeMode.Plugin()}},
})
if err != nil {
	log.Fatal(err)
}
question := genai.NewContentFromText(
	"What is the total of the open orders 1 to 3?", genai.RoleUser)
for event, err := range r.Run(ctx, "user", "session", question, agent.RunConfig{}) {
	if err != nil {
		log.Fatal(err)
	}
	if event.IsFinalResponse() && event.Content != nil {
		for _, part := range event.Content.Parts {
			fmt.Print(part.Text)
		}
	}
}
```

!!! warning "The Plugin is needed"
    The `Plugin` opens and closes the Session of each invocation. Without it in `runner.Config.PluginConfig`, the invocations of the agent fail.

## From an Executor

`NewTool` returns a `tool.Tool`, for the `Tools` of the agent:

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
	Name:        "orders",
	Instruction: "Answer with a program in run_python.",
	Model:       m,
	Tools:       []tool.Tool{runPython},
})
if err != nil {
	log.Fatal(err)
}
```

## Sessions

Each invocation of the runner has a Session of its own, which closes when the invocation ends or fails. The names that a program defines stay for the next programs of the invocation, and no other invocation sees them. With `NewTool`, the Executor is the session.

## Good to know

- **The context of a call.** A tool that a program calls gets the `agent.Context` of the call of `run_python`, and so the session of ADK, its state and the artifacts.
- **Long-running tools** and tools that stream are refused by `CodeMode`, as a program cannot wait for their end: give them to the agent.
- **Confirmations.** A tool that asks for a confirmation fails when the program calls it: give it to the agent.
- **Actions.** A tool that acts on the agent through its `Actions`, such as by a transfer to another agent, does so once the program has ended.
- **Schemas.** The parameters of a tool, as a `genai.Schema` or as JSON Schema, become the signature of its function.
