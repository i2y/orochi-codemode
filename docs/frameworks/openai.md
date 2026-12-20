# OpenAI SDK

The [OpenAI Go SDK](https://github.com/openai/openai-go) calls the OpenAI API. The package `github.com/i2y/orochi-codemode/openaisdk` gives an agent built on its Responses API Code Mode, with `NewTool`.

```console
$ go get github.com/i2y/orochi-codemode/openaisdk github.com/i2y/orochi
```

The SDK has no type for a tool that holds a Go function: its tools are only their definitions, and your code runs them. So there are no tools of the agent for `CodeMode` to call, and the package has only `NewTool`. The programs call the Go functions of an Executor, as [From an Executor](../guide/executor.md) shows.

## The tool

`NewTool` returns a `CodeTool`. `Param` is the function tool for `Responses.New`, and `Run` runs a function call and returns its `function_call_output` item. A loop of the Responses API runs it until the model answers:

```go
opts := orochi.ExecOptions{Stdlib: stdlib.FS, Tools: []orochi.Tool{lookupOrder}}
e, err := orochi.NewExecutor(opts)
if err != nil {
	log.Fatal(err)
}
defer e.Close()
runPython := openaisdk.NewTool(e, codemode.Options{
	Description: codemode.Describe(opts.ToolModule, opts.Tools),
})

client := openai.NewClient() // reads OPENAI_API_KEY
params := responses.ResponseNewParams{
	Model: openai.ChatModelGPT6_2Sol,
	Tools: []responses.ToolUnionParam{runPython.Param()},
	Input: responses.ResponseNewParamsInputUnion{
		OfString: openai.String("What is the total of the open orders 1 to 3?"),
	},
}
for {
	resp, err := client.Responses.New(ctx, params)
	if err != nil {
		log.Fatal(err)
	}
	var outputs []responses.ResponseInputItemUnionParam
	for _, item := range resp.Output {
		if item.Type != "function_call" {
			continue
		}
		out, err := runPython.Run(ctx, item.AsFunctionCall())
		if err != nil {
			log.Fatal(err)
		}
		outputs = append(outputs, out)
	}
	if len(outputs) == 0 { // no function call: the model has answered
		fmt.Println(resp.OutputText())
		return
	}
	params.PreviousResponseID = openai.String(resp.ID)
	params.Input = responses.ResponseNewParamsInputUnion{OfInputItemList: outputs}
}
```

## Sessions

The Executor is the session: the names that a program defines stay for every later call of the tool. Give each conversation an Executor of its own, and close it when the conversation ends.

## Good to know

- **`Run`** gives a call of another tool, or arguments without a string `code`, an output that says so, and a nil error. The error of `Run` is only for a run that could not happen, such as with a context that ended.
- **With the Chat Completions API,** define the function yourself, with the root package: `codemode.InputSchema` is the JSON Schema of its arguments, `codemode.Code` takes the program out of them, and `codemode.Run` runs it.
