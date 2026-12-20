# Tools as Python functions

`CodeMode` gives the programs the tools of the agent as functions of the module `tools`. It makes each one from what the framework knows of the tool: its name, its description, and the JSON Schema of its arguments, which the model would otherwise read.

## The signature

The model reads a function as a signature, then the description of the tool, and a line for each parameter that has a description of its own. From this schema of a tool `search-orders`:

```json
{"type": "object",
 "properties": {
   "query": {"type": "string", "description": "Words to look for."},
   "status": {"type": "string", "enum": ["open", "shipped"]},
   "limit": {"type": "integer"},
   "tags": {"type": "array", "items": {"type": "string"}},
   "customer": {"type": "object", "required": ["name"],
                "properties": {"name": {"type": "string"}, "city": {"type": "string"}}},
   "from-date": {"type": "string", "description": "The first day, as YYYY-MM-DD."},
   "class": {"type": "string"}},
 "required": ["query"]}
```

the model reads:

```text
search_orders(query: str, status: Literal["open", "shipped"] = ..., limit: int = ..., tags: list[str] = ..., customer: {"name": str, "city?": str} = ...)
    Finds orders.
    query: Words to look for.
    from-date: The first day, as YYYY-MM-DD.
    Pass "from-date" (str, optional) as **{"from-date": ...}.
    Pass "class" (str, optional) as **{"class": ...}.
```

- **The name** is the name of the tool, or the closest Python identifier to it: a character that an identifier cannot have becomes `_`, and a keyword of Python, or `ToolError`, gets a `_` after it.
- **The parameters** are the required ones, then the optional ones, with `= ...`; each group is in the order of the schema. A call may pass them by position, in this order, or by keyword.
- **A parameter that a keyword cannot name**, such as `from-date` or `class`, goes in a dict: `tools.search_orders("lamp", **{"from-date": "2026-01-01"})`.

The types of the schema become hints of Python:

| JSON Schema | Python |
|---|---|
| `string`, `integer`, `number`, `boolean`, `null` | `str`, `int`, `float`, `bool`, `None` |
| `array` of items | `list[...]` of their type |
| `object` with properties | `{"name": str, "city?": str}`, where `?` marks an optional property |
| `object` without properties | `dict` |
| `enum` | `Literal[...]` of its values |
| `anyOf`, `oneOf`, a list of types | the types joined, as <code>A &#124; B</code> |
| anything else, or deeper than five levels | `Any` |

A framework that describes the arguments in another form gives `CodeMode` the same schema: ADK Go's `genai.Schema` is turned into JSON Schema, and a tool of LangChainGo takes one string, `input`.

## A call

A program calls a function with Python values, and the tool gets them as the JSON object of its arguments, as the model would send it. What the tool returns reaches the program as follows:

- **JSON** arrives as Python values: dicts, lists, strings and numbers. A result that is a JSON object is a dict.
- **Other text** arrives as a `str`.
- **An error** raises `tools.ToolError` in the program, with the text of the error. The program can catch it and go on:

```python
import tools
try:
    tools.get_order(9)
except tools.ToolError as e:
    print(e)  # no order 9
```

A tool that panics fails the same way, with "the tool panicked" and the value of the panic: the program runs in your process, which a panic would end.

The calls of a program count toward `Limits.MaxToolCalls`, and their results toward `Limits.MaxResultSize`, as [The sandbox and the limits](limits.md) says.

## Go functions beside the tools

`Config.ExecOptions.Tools` are Go functions, `orochi.Tool`, that the programs can call too. They come before the tools of the agent in the module. [From an Executor](executor.md) shows how to write one.

For a framework that orochi-codemode does not support, `codemode.Tool` makes the `orochi.Tool` of any function whose arguments a JSON Schema describes, with the signature above:

```go
ot, err := codemode.Tool("get_order", "Returns an order.", schema,
	func(ctx context.Context, args string) (string, error) {
		// args is the JSON object of the arguments.
		return callTheTool(ctx, args)
	})
```

## What a program cannot call

A program cannot stop in the middle to wait for a person, or for a long task. `CodeMode` refuses these tools, or the program gets `tools.ToolError` when it calls them:

- a tool that requires approval or a confirmation, or that interrupts the agent to wait for an answer;
- a long-running tool of ADK Go;
- a tool whose result is more than text: an enhanced tool of Eino, a multipart tool of Genkit Go, a tool of Fantasy that returns an image or other media;
- a tool that only the caller of the agent runs, such as a tool of the Microsoft Agent Framework that is not a `FuncTool`.

Give these tools to the agent itself, beside `run_python`: the model can still call them, one at a time.

A tool that acts on the agent, such as by a transfer to another agent in ADK Go, does so once the program has ended. Give it to the agent itself too. A tool of Fantasy that ends the turn ends it once the program has ended, and the program can call no more tools after it.
