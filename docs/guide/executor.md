# From an Executor

`NewTool` makes `run_python` from an `orochi.Executor` that you make. The programs call the Go functions of the Executor's `ExecOptions.Tools`, which you write for them, instead of the tools of an agent.

Use it when:

- the functions are your own Go code, not tools that the agent already has;
- you use the OpenAI SDK, whose tools hold no Go code that `CodeMode` could call;
- you keep a conversation yourself and want its programs in one Executor.

## A Go function

An `orochi.Tool` is a function of the module `tools`. `Call` gets the arguments as a JSON object, and returns JSON, which the program gets as Python values, or other text, which it gets as a `str`. An error raises `tools.ToolError` in the program.

```go
// lookupOrder is the Go function that a program calls as
// tools.lookup_order(order_id).
var lookupOrder = orochi.Tool{
	Name:        "lookup_order",
	Description: "lookup_order(order_id) returns a dict with id, customer, total and status.",
	Params:      []string{"order_id"},
	Call: func(ctx context.Context, args string) (string, error) {
		var in struct {
			OrderID int `json:"order_id"`
		}
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return "", err
		}
		o, err := findOrder(ctx, in.OrderID)
		if err != nil {
			return "", err
		}
		b, err := json.Marshal(o)
		return string(b), err
	},
}
```

`Params` names the positional parameters, so a program can call `tools.lookup_order(2)` as well as `tools.lookup_order(order_id=2)`. The `Description` is the docstring of the function, and what the model reads of it.

orochi's guide to [running code from AI agents](https://i2y.github.io/orochi/guide/agents/) has more on tools: their concurrency, and `Mutating` and `Keys` for those that change state.

## The tool

Give `NewTool` the Executor, and a description that tells the model of the functions. `codemode.Describe` writes it from the `ExecOptions`:

=== "Eino"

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

=== "ADK Go"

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

=== "Genkit Go"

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

=== "Microsoft Agent Framework"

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

=== "LangChainGo"

    ```go
    opts := orochi.ExecOptions{Stdlib: stdlib.FS, Tools: []orochi.Tool{lookupOrder}}
    e, err := orochi.NewExecutor(opts)
    if err != nil {
    	log.Fatal(err)
    }
    defer e.Close()

    runPython := langchaingo.NewTool(e, codemode.Options{
    	Description: codemode.Describe(opts.ToolModule, opts.Tools),
    })
    ```

=== "Fantasy"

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

=== "Anthropic SDK"

    `CodeTool` has `Param`, the tool for `Messages.New`, and `Run`, which runs a `tool_use` block and returns its `tool_result` block:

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

=== "OpenAI SDK"

    `CodeTool` has `Param`, the function tool for `Responses.New`, and `Run`, which runs a function call and returns its `function_call_output` item:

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

A `Description` that starts with the signature of the function is used as it is. For `lookup_order`, the model reads:

```text
Runs a Python 3.14 program, and returns what it prints and the value of its last expression. Only that comes back to you, so do the loops, filters, joins and sums in the program, and return the answer instead of the raw data.

- Names stay from one call of this tool to the next.
- The standard library is there. NumPy and pandas are not.
- The program can call the functions below: start with "import tools" and call tools.NAME(...). A result in JSON arrives as Python dicts and lists. A failed call raises tools.ToolError.

Functions:

lookup_order(order_id) returns a dict with id, customer, total and status.
```

A `Description` that does not start with the signature gets one, made of the name and the `Params`. Without a `Description` in `codemode.Options`, the tool describes a program with no functions: give one whenever the Executor has tools.

## A program

A program can print its answer instead of returning it:

```python
import tools
open_total = 0
for i in (1, 2, 3):
    o = tools.lookup_order(i)
    if o["status"] == "open":
        open_total += o["total"]
print("open:", open_total)
```

```json
{"stop":"finished","stdout":"open: 400\n","stderr":"","duration_ns":461042,
 "steps":0,"tool_calls":3,"result_size":174,"process_memory":25755960}
```

## The Executor is the session

The names that a program defines stay in the Executor, for every later call of the tool: a program can go on from `open_total`. Give each conversation an Executor of its own, and `Close` it when the conversation ends. The programs of one Executor run one at a time.

Set the limits of the programs in the `ExecOptions` of the Executor. orochi keeps 1 MiB of output by default, where a `codemode.Session` keeps `codemode.DefaultMaxOutput`, 32 KiB, as the output goes into the context of the model. Set `Limits.MaxOutput` to keep the same here:

```go
opts.Limits.MaxOutput = codemode.DefaultMaxOutput
```

[The sandbox and the limits](limits.md) has the rest.

## Without a framework

`codemode.Run` runs a program in an Executor and returns its `Result` in JSON, the answer of the tool to the model. `codemode.Code` takes the program out of the arguments of a call of the tool, and `codemode.InputSchema` is the JSON Schema of those arguments. With them, any loop of a model can run `run_python`:

```go
code, err := codemode.Code(arguments) // the JSON arguments of the call
if err != nil {
	return err // tell the model that the call has no "code"
}
result, err := codemode.Run(ctx, e, code)
```
