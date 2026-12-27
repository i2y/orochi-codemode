# How Code Mode works

An agent framework gives a model tools, and the model calls them one at a time. Each call is a round trip to the model, and each result goes into its context, whole, even when the answer needs one number of it.

In Code Mode, the model gets one tool more, `run_python`, and writes a program that calls the other tools as Python functions. The program does the loops, the filters and the sums, and only what it returns goes back to the model. orochi runs it in your process, under its sandbox.

## The tool

`run_python` takes one argument, the program:

```json
{"type":"object","properties":{"code":{"type":"string","description":"The Python program to run."}},"required":["code"]}
```

Its description tells the model what a program can do, and gives the signature of each function. For the tools `get_order` and `remember`:

```text
Runs a Python 3.15 program, and returns what it prints and the value of its last expression. Only that comes back to you, so do the loops, filters, joins and sums in the program, and return the answer instead of the raw data.

- Names stay from one call of this tool to the next.
- The standard library is there. NumPy and pandas are not.
- The program can call the functions below: start with "import tools" and call tools.NAME(...). A result in JSON arrives as Python dicts and lists. A failed call raises tools.ToolError.

Functions:

get_order(id: int)
    Returns an order.
    id: The number of the order.

remember(key: str, value: str)
    Keeps a note in the session.
```

`codemode.Describe` writes it, and `CodeMode` describes the tools that it gives the programs. `codemode.Options` gives the tool another name or description.

## A program

A program imports the module `tools` and calls its functions, by position or by keyword. A result in JSON arrives as Python dicts and lists:

```python
import tools
orders = [tools.get_order(i) for i in (1, 2, 3)]
sum(o["total"] for o in orders if o["status"] == "open")
```

What the program prints, and the value of its last expression, go back to the model. The names that it defines stay for the next program of the session, so a later program can go on from `orders`:

```python
[o["customer"] for o in orders]
```

## The Result

The tool answers with orochi's `Result`, in JSON:

```json
{"stop":"finished","stdout":"","stderr":"","value":"400","duration_ns":500833,
 "steps":0,"tool_calls":3,"result_size":164,"process_memory":26177096}
```

| Field | What it is |
|---|---|
| `stop` | Why the program stopped: `finished`, or what ended it (below). |
| `stdout`, `stderr` | What the program wrote, up to `Limits.MaxOutput` together. |
| `output_dropped` | The bytes of output past `Limits.MaxOutput`, which were dropped. |
| `value` | `repr()` of the value of the last statement, when it is an expression, as the Python prompt shows it. |
| `value_truncated` | Whether `value` was cut at `Limits.MaxOutput`. |
| `exception` | The exception that ended the program: its `type`, `message` and `traceback`. |
| `hint` | Advice for the model, such as to use the standard library when it imported NumPy. |
| `exit_code` | The code of the `SystemExit` that ended the program. |
| `duration_ns` | The wall time of the program. |
| `steps` | The steps that the program took, under `Limits.MaxSteps`; 0 without a budget. |
| `tool_calls` | The calls of tools that the program made. |
| `result_size` | The bytes of output and of the results of the tool calls. |
| `process_memory` | The memory in use when the program ended, of the whole process. |
| `session_lost` | The session ended, and with it its names: the child process of orochi's `ChildProcess` backend, or, in your process, the interpreter after a mistake in orochi's own code. |

`stop` says what ended a program that did not finish: `exception`, `exit`, `memory`, or a limit, `time`, `steps`, `tool_calls` or `result_size`. `cancelled` is a context that was cancelled, and `crash` is a session that ended by itself, as `session_lost` says.

## When a program fails

What goes wrong in a program is an answer for the model, which can send a program that works. Here a tool failed, and the program did not catch its `ToolError`:

```json
{"stop":"exception","stdout":"","stderr":"",
 "exception":{"type":"tools.ToolError","message":"no order 9",
   "traceback":"Traceback (most recent call last):\n  File \"<cell-2>\", line 2, in <module>\n    tools.get_order(9)\n    ~~~~~~~~~~~~~~~^^^\ntools.ToolError: no order 9\n"},
 "duration_ns":459084,"steps":0,"tool_calls":1,"result_size":0,"process_memory":26112104}
```

The tool fails only when it cannot run a program: when its context ended, or its Executor cannot run code, such as a closed one. In many frameworks an error of a tool ends the run, and the model would not see the exception.

Where the framework marks a failed tool result for the model, a program that did not finish is one: an `is_error` result with the Anthropic SDK's `Run`, and `IsError` in Fantasy. The Result is the content in either case.

## Why a program

- **Fewer round trips.** A program that calls ten tools is one call of `run_python`, not ten turns of the model.
- **A smaller context.** The data of the calls stays in the program. The model gets the answer, not every order that led to it.
- **Code that the model knows.** Models write Python well, and they can join, filter and count in it without a tool for each.

This pays when an answer needs many calls or many records. For a single lookup it does not: [What Code Mode saves](measurements.md) has the numbers.

The program runs under orochi's sandbox, which lets it reach no file, no host and no process unless you allow it, and under limits of time, steps, output and tool calls. [The sandbox and the limits](limits.md) has them.
