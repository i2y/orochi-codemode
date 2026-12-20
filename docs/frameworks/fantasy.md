# Fantasy

[Fantasy](https://github.com/charmbracelet/fantasy) is Charm's framework for agents in Go, on the models of many providers, and the one that Crush uses. The package `github.com/i2y/orochi-codemode/charmfantasy` gives its agents Code Mode: `CodeMode` makes the agent, whose model has the tool `run_python`, whose programs call the tools.

```console
$ go get github.com/i2y/orochi-codemode/charmfantasy github.com/i2y/orochi
```

The package is not named `fantasy`, so that a program imports it beside `charm.land/fantasy` without renaming either.

## From the tools of the agent

A tool of Fantasy, such as `fantasy.NewAgentTool` makes:

```go
type orderID struct {
	ID int `json:"id" description:"The number of the order."`
}

var getOrder = fantasy.NewAgentTool("get_order", "Returns an order.",
	func(ctx context.Context, in orderID, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
		o, err := findOrder(ctx, in.ID)
		if err != nil {
			return fantasy.NewTextErrorResponse(err.Error()), nil
		}
		b, err := json.Marshal(o)
		return fantasy.NewTextResponse(string(b)), err
	})
```

Fantasy has no middleware, and an agent of Fantasy takes no tools once it is made. So `CodeMode` makes the agent, from the model, the tools, and the options of `fantasy.NewAgent`:

```go
provider, err := anthropic.New(anthropic.WithAPIKey(os.Getenv("ANTHROPIC_API_KEY")))
if err != nil {
	log.Fatal(err)
}
model, err := provider.LanguageModel(ctx, "claude-sonnet-5-5")
if err != nil {
	log.Fatal(err)
}
cfg := codemode.Config{ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS}}
agent, err := charmfantasy.CodeMode(model, []fantasy.AgentTool{getOrder}, cfg,
	fantasy.WithSystemPrompt("Answer with a program in run_python."))
if err != nil {
	log.Fatal(err)
}
result, err := agent.Generate(ctx, fantasy.AgentCall{
	Prompt: "What is the total of the open orders 1 to 3?",
})
if err != nil {
	log.Fatal(err)
}
fmt.Println(result.Response.Content.Text())
```

The agent has, beside `run_python`, the tools in the options, given with `fantasy.WithTools`: those that the model calls itself.

## From an Executor

`NewTool` returns a `fantasy.AgentTool`, for `fantasy.WithTools`:

```go
opts := orochi.ExecOptions{Stdlib: stdlib.FS, Tools: []orochi.Tool{lookupOrder}}
e, err := orochi.NewExecutor(opts)
if err != nil {
	log.Fatal(err)
}
defer e.Close()

runPython := charmfantasy.NewTool(e, codemode.Options{
	Description: codemode.Describe(opts.ToolModule, opts.Tools),
})
agent := fantasy.NewAgent(model, fantasy.WithTools(runPython))
result, err := agent.Generate(ctx, fantasy.AgentCall{
	Prompt: "What is the total of the open orders 1 to 3?",
})
if err != nil {
	log.Fatal(err)
}
fmt.Println(result.Response.Content.Text())
```

## Sessions

Each `Generate` and `Stream` of the agent has a Session of its own, which closes when it returns. The names that a program defines stay for the next programs of the run, and no other run sees them. With `NewTool`, the Executor is the session.

## A call of a tool

A program calls a tool with the `ToolCall` that the agent would make. Its ID is that of the call of `run_python`, a slash and a number, such as `call_0/2`. The required parameters are checked first, as the agent checks them.

What the tool responds reaches the program as follows:

- A text response is the result.
- A response that `IsError` raises `tools.ToolError`, with its text.
- An image or other media raises `tools.ToolError` too, as a program gets only text: give such tools to the agent, in the options.

The response of `run_python` itself `IsError` when the program did not finish, such as when an exception ended it. Its content is the `Result` either way.

## Good to know

- **Parallel.** A tool that is not `Parallel` runs alone: no other call of the program runs beside it, as the agent would run it.
- **The end of a turn.** When a response sets `StopTurn`, the program gets its text, and its later calls of tools fail. The turn of the agent ends with the program, as the response of `run_python` sets `StopTurn` too.
- **`ActiveTools`.** A call that names its `ActiveTools` must name `run_python` too.
- **`PrepareStep`.** A `PrepareStep` that sets the `Tools` of a step leaves `run_python` out of that step.
