---
hide:
  - navigation
  - toc
---

# orochi-codemode

**Code Mode for Go agents.** Instead of calling the tools of an agent one at a time, the model writes one Python program that calls them as functions. [orochi](https://github.com/i2y/orochi), a Python 3.14 interpreter in pure Go, runs the program in your process, under its sandbox, and only what the program returns goes back to the model.

=== "What you write"

    With Eino, `CodeMode` makes a middleware that gives each run of the agent the tool `run_python`, whose programs call the tools:

    ```go
    mw, err := eino.CodeMode(ctx, &eino.Config{
    	ToolsNodeConfig: compose.ToolsNodeConfig{Tools: []tool.BaseTool{getOrder}},
    	ExecOptions:     orochi.ExecOptions{Stdlib: stdlib.FS},
    })
    if err != nil {
    	log.Fatal(err)
    }
    agent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
    	Name:     "orders",
    	Model:    model,
    	Handlers: []adk.ChatModelAgentMiddleware{mw},
    })
    ```

=== "What the model sends"

    One call of `run_python`, with a program that calls `get_order` three times:

    ```python
    import tools
    orders = [tools.get_order(i) for i in (1, 2, 3)]
    sum(o["total"] for o in orders if o["status"] == "open")
    ```

=== "What it gets back"

    The `Result` of the program, in JSON. The three orders stayed in the program, and only the total went into the context of the model:

    ```json
    {"stop":"finished","stdout":"","stderr":"","value":"400","duration_ns":500833,
     "steps":0,"tool_calls":3,"result_size":164,"process_memory":26177096}
    ```

## What it does

<div class="grid cards" markdown>

-   :lucide-route: **One round trip for many calls**

    ---

    The model calls the tools from a program, so the loops, filters, joins and sums run in the program. Only the answer goes back into the context of the model, not the data of each call.

    [:lucide-arrow-right: How Code Mode works](guide/code-mode.md)

-   :lucide-wrench: **The tools that you already have**

    ---

    `CodeMode` turns the tools of the agent into Python functions, with signatures from their JSON Schemas. A tool that fails raises `tools.ToolError`, which the program can catch.

    [:lucide-arrow-right: Tools as Python functions](guide/tools.md)

-   :lucide-layers: **Eight frameworks and SDKs**

    ---

    Eino, ADK Go, Genkit Go, the Microsoft Agent Framework, LangChainGo, Fantasy, and the Anthropic and OpenAI SDKs. Each has a Go module of its own, so that a program gets only the framework that it uses.

    [:lucide-arrow-right: Frameworks](frameworks/index.md)

-   :lucide-boxes: **A session for each run**

    ---

    The names that a program defines stay for the next program of the run. In Eino, ADK Go, the Microsoft Agent Framework and Fantasy, each run of the agent has a session of its own, which no other run sees.

    [:lucide-arrow-right: Sessions](guide/sessions.md)

-   :lucide-shield-check: **orochi's sandbox**

    ---

    A program reaches no file, no host and no process unless you allow it: its tools are all that it reaches. Limits bound its time, steps, output and tool calls.

    [:lucide-arrow-right: The sandbox and the limits](guide/limits.md)

-   :lucide-feather: **Pure Go**

    ---

    The interpreter is a Go package, with the standard library inside. There is no cgo and no Python to install, and the program runs in your process.

    [:lucide-arrow-right: Install](start/install.md)

</div>

## For your API too

The module `connectgo` gives Code Mode to a [connect-go](https://github.com/connectrpc/connect-go) API that you serve, for any agent that speaks MCP. An MCP server with two tools, `search` and `execute`, runs the programs that read and call its RPCs, with the RPCs of services that others serve, the operations of REST APIs from their OpenAPI documents, and the tools of other MCP servers.

[:lucide-arrow-right: Connect services](server/connect.md)

## Is it for you?

**A good fit:**

- An agent whose answers take several tool calls: look up, filter, join, count.
- Tools that return much more data than the answer needs.
- An agent in Go, in one of the frameworks above or on the Anthropic or OpenAI SDK.
- An API in connect-go v2 that agents should use, through MCP.

**Not a fit:**

- Tools that stop to ask a person, such as for an approval: a program cannot wait for the answer. Keep such tools with the agent, as [What a program cannot call](guide/tools.md#what-a-program-cannot-call) says.
- Programs that need NumPy or pandas. orochi runs pure Python, with the standard library.

!!! note "Status"
    orochi-codemode is young and has no release yet, and its API may change before the first one. It needs Go 1.27 and orochi v0.10.2.
