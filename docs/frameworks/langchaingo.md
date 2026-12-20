# LangChainGo

[LangChainGo](https://github.com/tmc/langchaingo) is the Go port of LangChain. The package `github.com/i2y/orochi-codemode/langchaingo` gives its agents Code Mode: `CodeMode` returns the tool `run_python`, whose programs call the tools, and the `codemode.Session` in which they run.

```console
$ go get github.com/i2y/orochi-codemode/langchaingo github.com/i2y/orochi
```

## From the tools of the agent

A tool of LangChainGo takes one string, and returns one:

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

So the function that a program calls takes one string too, `input`:

```text
get_order(input: str)
    Returns the order whose number is the input.
    input: The input of the tool.
```

A result in JSON arrives in the program as Python values, so `tools.get_order("2")["customer"]` is the customer of the order.

Give the tools to `CodeMode`, and the tool that it returns to the agent, in place of the tools:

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

## From an Executor

`NewTool` returns a `tools.Tool`:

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

## Sessions

LangChainGo does not tell a tool when a conversation starts or ends, so `CodeMode` returns the Session beside the tool. All the calls of the tool share it: give each conversation a tool of its own, and close the Session when the conversation ends. With `NewTool`, the Executor is the session.

## Good to know

- **The input of `run_python`** is the program, or a JSON object whose string `code` is the program, as a model may send either.
