# Genkit Go

[Genkit](https://github.com/firebase/genkit) is Google's framework for AI applications, and Genkit Go is its Go SDK. The package `github.com/i2y/orochi-codemode/genkitgo` gives its generations Code Mode: `CodeMode` returns the tool `run_python`, whose programs call the tools, and the `codemode.Session` in which they run.

```console
$ go get github.com/i2y/orochi-codemode/genkitgo github.com/i2y/orochi
```

## From the tools of the agent

A tool of Genkit, such as `genkit.DefineTool` makes:

```go
type orderID struct {
	ID int `json:"id" jsonschema_description:"The number of the order."`
}

func defineGetOrder(g *genkit.Genkit) ai.Tool {
	return genkit.DefineTool(g, "get_order", "Returns an order.",
		func(ctx *ai.ToolContext, in orderID) (order, error) {
			return findOrder(ctx, in.ID)
		})
}
```

Give the tools to `CodeMode`, and the tool that it returns to the generation, in place of the tools:

```go
// The Gemini plugin reads GEMINI_API_KEY or GOOGLE_API_KEY.
g := genkit.Init(ctx,
	genkit.WithPlugins(&googlegenai.GoogleAI{}),
	genkit.WithDefaultModel("googleai/gemini-flash-latest"),
)
cfg := codemode.Config{ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS}}
runPython, session, err := genkitgo.CodeMode([]ai.Tool{defineGetOrder(g)}, cfg)
if err != nil {
	log.Fatal(err)
}
defer session.Close()

answer, err := genkit.GenerateText(ctx, g,
	ai.WithSystem("Answer with a program in run_python."),
	ai.WithPrompt("What is the total of the open orders 1 to 3?"),
	ai.WithTools(runPython),
)
if err != nil {
	log.Fatal(err)
}
fmt.Println(answer)
```

## From an Executor

`NewTool` returns an `ai.Tool`:

```go
opts := orochi.ExecOptions{Stdlib: stdlib.FS, Tools: []orochi.Tool{lookupOrder}}
e, err := orochi.NewExecutor(opts)
if err != nil {
	log.Fatal(err)
}
defer e.Close()

runPython := genkitgo.NewTool(e, codemode.Options{
	Description: codemode.Describe(opts.ToolModule, opts.Tools),
})
answer, err := genkit.GenerateText(ctx, g,
	ai.WithPrompt("What is the total of the open orders 1 to 3?"),
	ai.WithTools(runPython),
)
if err != nil {
	log.Fatal(err)
}
fmt.Println(answer)
```

## Sessions

Genkit does not tell a tool when a conversation starts or ends, so `CodeMode` returns the Session beside the tool. All the calls of the tool share it: give each conversation a tool of its own, and close the Session when the conversation ends. With `NewTool`, the Executor is the session.

## Good to know

- **Multipart tools** are refused by `CodeMode`, as a program would get their output without their parts: give them to the generation.
- **Interrupts.** A tool that interrupts, to wait for an answer from outside, fails in the program, which cannot wait for one: give it to the generation itself.
