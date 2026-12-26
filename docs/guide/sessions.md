# Sessions

The names that a program defines stay for the next program of the same session, as the cells of a notebook do. A model can look up the orders in one program, and count them in the next:

```python
import tools
orders = [tools.get_order(i) for i in (1, 2, 3)]
sum(o["total"] for o in orders if o["status"] == "open")
```

```python
[o["customer"] for o in orders]
```

```json
{"stop":"finished","stdout":"","stderr":"","value":"['Aiko', 'Ben', 'Chen']", ...}
```

A session is an orochi Executor, which `codemode.Session` holds.

## What a session is, in each framework

| Framework | A session is |
|---|---|
| Eino | each run of the agent |
| ADK Go | each invocation of the runner |
| Microsoft Agent Framework | each run of the agent |
| Fantasy | each `Generate` and `Stream` of the agent |
| Genkit Go | the `codemode.Session` that `CodeMode` returns |
| LangChainGo | the `codemode.Session` that `CodeMode` returns |
| Anthropic SDK | the `codemode.Session` that `CodeMode` returns |
| `NewTool`, in any framework | the Executor that you give it |

**A session for each run.** In Eino, ADK Go, the Microsoft Agent Framework and Fantasy, `CodeMode` opens a Session when a run starts, and closes it when the run ends or fails. No other run sees its names, even when one agent serves many conversations at once.

**A session that you close.** In Genkit Go, LangChainGo and the Anthropic SDK, nothing tells `CodeMode` when a run starts or ends. It returns the `codemode.Session` beside the tool, which all the calls of the tool share: give each conversation a tool of its own, and close the Session when the conversation ends.

```go
runPython, session, err := genkitgo.CodeMode(tools, cfg)
if err != nil {
	log.Fatal(err)
}
defer session.Close()
```

**A session of your own.** With `NewTool`, the Executor that you give the tool is the session, until you close it.

## What a session costs

A Session starts its Executor at its first program, so a run whose model sends none costs little. From then on, the session holds an interpreter until it closes: a run that ends, or your `Close`.

The programs of one session run one at a time, and the methods of a Session may be called from any goroutine. Sessions run in parallel with one another.

`Close` ends the session, and the program that it runs.

## A Session for your own loop

`codemode.Session` serves a loop of a model that orochi-codemode has no package for. `NewSession` takes the `ExecOptions` of the programs, `Describe` gives the description of the tool, and `Run` runs a program and returns its `Result` in JSON:

```go
s, err := codemode.NewSession(orochi.ExecOptions{Stdlib: stdlib.FS, Tools: tools})
if err != nil {
	log.Fatal(err)
}
defer s.Close()

description := s.Describe() // give the model the tool run_python with this description

// For each call of the tool:
code, err := codemode.Code(arguments)
if err != nil {
	return err
}
result, err := s.Run(ctx, code)
```

`codemode.Tool` turns a tool of any framework into an `orochi.Tool` for its `Tools`, as [Tools as Python functions](tools.md#go-functions-beside-the-tools) shows.

## With a child process

With orochi's `ChildProcess` backend, a session lives in a child process. When the child is killed or crashes, the `Result` has `"session_lost": true`: the names of the session are gone, and its `hint` tells the model so. The next program starts a new session, with the same options. In your process, the same happens when a mistake in orochi's own code ends the interpreter of a session. [The sandbox and the limits](limits.md#a-process-for-each-session) has more.
