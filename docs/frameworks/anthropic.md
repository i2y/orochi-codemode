# Anthropic SDK

The [Anthropic Go SDK](https://github.com/anthropics/anthropic-sdk-go) calls the Claude API. The package `github.com/i2y/orochi-codemode/anthropicsdk` gives an agent built on it Code Mode: `CodeMode` returns the tool `run_python`, whose programs call the tools of the SDK's tool runner, and the `codemode.Session` in which they run.

```console
$ go get github.com/i2y/orochi-codemode/anthropicsdk github.com/i2y/orochi
```

## From the tools of the agent

A tool of the SDK's tool runner, such as `toolrunner.NewBetaTool` makes:

```go
type orderID struct {
	ID int `json:"id"`
}

var getOrder = toolrunner.NewBetaTool("get_order", "Returns an order.",
	anthropic.BetaToolInputSchemaParam{
		Properties: map[string]any{
			"id": map[string]any{
				"type":        "integer",
				"description": "The number of the order.",
			},
		},
		Required: []string{"id"},
	},
	func(ctx context.Context, in orderID) (anthropic.BetaToolResultBlockParamContentUnion, error) {
		o, err := findOrder(ctx, in.ID)
		if err != nil {
			return anthropic.BetaToolResultBlockParamContentUnion{}, err
		}
		b, err := json.Marshal(o)
		return anthropic.BetaToolResultBlockParamContentUnion{
			OfText: &anthropic.BetaTextBlockParam{Text: string(b)},
		}, err
	})
```

Give the tools to `CodeMode`, and the tool that it returns to the tool runner, in place of the tools:

```go
cfg := codemode.Config{ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS}}
runPython, session, err := anthropicsdk.CodeMode([]anthropic.BetaTool{getOrder}, cfg)
if err != nil {
	log.Fatal(err)
}
defer session.Close()

client := anthropic.NewClient() // reads ANTHROPIC_API_KEY
question := anthropic.NewBetaUserMessage(
	anthropic.NewBetaTextBlock("What is the total of the open orders 1 to 3?"))
params := anthropic.BetaMessageNewParams{
	Model:     anthropic.ModelClaudeSonnet5_5,
	MaxTokens: 4096,
	Messages:  []anthropic.BetaMessageParam{question},
}
runner := client.Beta.Messages.NewToolRunner([]anthropic.BetaTool{runPython},
	anthropic.BetaToolRunnerParams{BetaMessageNewParams: params})
msg, err := runner.RunToCompletion(ctx)
if err != nil {
	log.Fatal(err)
}
for _, block := range msg.Content {
	if block.Type == "text" {
		fmt.Println(block.Text)
	}
}
```

## From an Executor

`NewTool` returns a `CodeTool`. With the Messages API, `Param` is the tool for `Messages.New`, and `Run` runs a `tool_use` block and returns its `tool_result` block:

```go
opts := orochi.ExecOptions{Stdlib: stdlib.FS, Tools: []orochi.Tool{lookupOrder}}
e, err := orochi.NewExecutor(opts)
if err != nil {
	log.Fatal(err)
}
defer e.Close()
runPython := anthropicsdk.NewTool(e, codemode.Options{
	Description: codemode.Describe(opts.ToolModule, opts.Tools),
})

client := anthropic.NewClient() // reads ANTHROPIC_API_KEY
messages := []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock(
	"What is the total of the open orders 1 to 3?"))}
for {
	msg, err := client.Messages.New(ctx, anthropic.MessageNewParams{
		Model:     anthropic.ModelClaudeSonnet5_5,
		MaxTokens: 4096,
		Tools:     []anthropic.ToolUnionParam{runPython.Param()},
		Messages:  messages,
	})
	if err != nil {
		log.Fatal(err)
	}
	messages = append(messages, msg.ToParam())
	var text strings.Builder
	var results []anthropic.ContentBlockParamUnion
	for _, block := range msg.Content {
		switch b := block.AsAny().(type) {
		case anthropic.TextBlock:
			text.WriteString(b.Text)
		case anthropic.ToolUseBlock:
			result, err := runPython.Run(ctx, b)
			if err != nil {
				log.Fatal(err)
			}
			results = append(results, result)
		}
	}
	if msg.StopReason != anthropic.StopReasonToolUse {
		fmt.Println(text.String())
		return
	}
	messages = append(messages, anthropic.NewUserMessage(results...))
}
```

## Sessions

The SDK does not tell a tool when a conversation starts or ends, so `CodeMode` returns the Session beside the tool. All the calls of the tool share it: give each conversation a tool of its own, and close the Session when the conversation ends. With `NewTool`, the Executor is the session.

## Good to know

- **A `CodeTool` serves both.** It is an `anthropic.BetaTool`, for the tool runner, and it has `Param` and `Run`, for the Messages API.
- **`Run`** marks the `tool_result` of a program that did not finish as an error, `is_error`; its content is the `Result` either way. A `tool_use` block of another tool, or one without a string `code`, gets an error result too. The error of `Run` is only for a run that could not happen, such as with a context that ended.
- **`Execute`,** which the tool runner calls, returns the `Result` of a program that did not finish as an ordinary result, and input without a string `code` as an error, which the runner gives the model as an error result.
- **The result of a tool** reaches the program as the text of its text blocks, joined by a newline. When a block is not text, the program gets the JSON of all the blocks.
