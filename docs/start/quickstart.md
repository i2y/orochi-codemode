# Quick start

Code Mode takes three steps, in every framework:

1. Define the tools of the agent, as the framework defines them.
2. Give them to `CodeMode`, which makes the tool `run_python`, whose programs call them.
3. Give the agent `run_python` in place of the tools.

The tool of this page looks an order up. `findOrder` stands for your own code, such as a query of a database:

```go
type order struct {
	ID       int    `json:"id"`
	Customer string `json:"customer"`
	Total    int    `json:"total"`
	Status   string `json:"status"`
}

func findOrder(ctx context.Context, id int) (order, error)
```

## The tool

Define it as you would for the agent. The description of its parameter goes into the signature that the model reads.

=== "Eino"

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

=== "ADK Go"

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

=== "Genkit Go"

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

=== "Microsoft Agent Framework"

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

=== "LangChainGo"

    A tool of LangChainGo takes one string, so the program passes the number as a string:

    ```go
    // getOrder is a tool of LangChainGo, whose one input is the number of the
    // order.
    type getOrder struct{}

    func (getOrder) Name() string { return "get_order" }
    func (getOrder) Description() string {
    	return "Returns the order whose number is the input."
    }

    func (getOrder) Call(ctx context.Context, input string) (string, error) {
    	id, err := strconv.Atoi(strings.TrimSpace(input))
    	if err != nil {
    		return "", err
    	}
    	o, err := findOrder(ctx, id)
    	if err != nil {
    		return "", err
    	}
    	b, err := json.Marshal(o)
    	return string(b), err
    }
    ```

=== "Fantasy"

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

=== "Anthropic SDK"

    A tool of the SDK's tool runner:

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

=== "OpenAI SDK"

    The OpenAI SDK has no type for a tool that runs Go code, so there are no tools of the agent for the programs to call. Give the programs Go functions instead, as [From an Executor](../guide/executor.md) shows.

## The agent

`CodeMode` takes the tools, and the `ExecOptions` of the programs: here only the standard library, so that a program reaches nothing but its tools.

=== "Eino"

    `CodeMode` returns a middleware, which gives each run of the agent the tool, with a session of its own:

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

=== "ADK Go"

    `CodeMode` returns a `Toolset` for the agent, and a `Plugin` for the runner, which opens and closes the session of each invocation:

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

=== "Genkit Go"

    `CodeMode` returns the tool and the `codemode.Session` of its programs. Give each conversation a tool of its own, and close the Session when the conversation ends:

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

=== "Microsoft Agent Framework"

    `CodeMode` returns a middleware, which gives each run of the agent the tool, with a session of its own:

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

=== "LangChainGo"

    `CodeMode` returns the tool and the `codemode.Session` of its programs. Give each conversation a tool of its own, and close the Session when the conversation ends:

    ```go
    cfg := codemode.Config{ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS}}
    runPython, session, err := langchaingo.CodeMode([]tools.Tool{getOrder{}}, cfg)
    if err != nil {
    	log.Fatal(err)
    }
    defer session.Close()

    llm, err := openai.New(openai.WithModel("gpt-5")) // reads OPENAI_API_KEY
    if err != nil {
    	log.Fatal(err)
    }
    agent := agents.NewOpenAIFunctionsAgent(llm, []tools.Tool{runPython},
    	agents.NewOpenAIOption().WithSystemMessage("Answer with a program in run_python."))
    question := "What is the total of the open orders 1 to 3?"
    answer, err := chains.Run(ctx, agents.NewExecutor(agent), question)
    if err != nil {
    	log.Fatal(err)
    }
    fmt.Println(answer)
    ```

=== "Fantasy"

    `CodeMode` makes the agent, from the model and the options of `fantasy.NewAgent`. Each `Generate` and `Stream` of the agent has a session of its own:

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

=== "Anthropic SDK"

    `CodeMode` returns the tool, for the SDK's tool runner, and the `codemode.Session` of its programs. Give each conversation a tool of its own, and close the Session when the conversation ends:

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

=== "OpenAI SDK"

    See [OpenAI SDK](../frameworks/openai.md): its `NewTool` makes `run_python` from an Executor, and a loop of the Responses API runs it.

## What the model sees

The model sees one tool, `run_python`, with one argument, `code`. Its description says what a program can do, and lists the functions:

```text
Runs a Python 3.14 program, and returns what it prints and the value of its last expression. Only that comes back to you, so do the loops, filters, joins and sums in the program, and return the answer instead of the raw data.

- Names stay from one call of this tool to the next.
- The standard library is there. NumPy and pandas are not.
- The program can call the functions below: start with "import tools" and call tools.NAME(...). A result in JSON arrives as Python dicts and lists. A failed call raises tools.ToolError.

Functions:

get_order(id: int)
    Returns an order.
    id: The number of the order.
```

To the question of the example, a model can send:

```python
import tools
orders = [tools.get_order(i) for i in (1, 2, 3)]
sum(o["total"] for o in orders if o["status"] == "open")
```

and it gets back the `Result` of the program, with the value of its last expression:

```json
{"stop":"finished","stdout":"","stderr":"","value":"400","duration_ns":500833,
 "steps":0,"tool_calls":3,"result_size":164,"process_memory":26177096}
```

## Next

- [How Code Mode works](../guide/code-mode.md): the tool, the programs and their Results.
- [Tools as Python functions](../guide/tools.md): how a tool becomes a function, and the tools that a program cannot call.
- The page of your framework, in [Frameworks](../frameworks/index.md).
