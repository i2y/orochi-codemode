# The sandbox and the limits

A program comes from a model, so it runs as untrusted code: under orochi's sandbox, and under limits on each run. Both are in the `ExecOptions` of the programs, `codemode.Config.ExecOptions` with `CodeMode`, or those of your Executor with `NewTool`.

## The sandbox

When `ExecOptions.Sandbox` is nil, a program reaches no file, no host and no process: its tools are all that it reaches. `open`, `socket`, `subprocess` and `os.system` fail with `PermissionError`.

To give the programs a directory to work in, or hosts to reach, list them:

```go
codemode.Config{ExecOptions: orochi.ExecOptions{
	Stdlib: stdlib.FS,
	Sandbox: &orochi.Sandbox{
		Read:  []string{"./data"},
		Write: []string{"./scratch"},
		Net:   []string{"api.example.com:443"},
	},
}}
```

| Field | What it allows |
|---|---|
| `Read` | Reading the files and the trees of the directories. |
| `Write` | Writing them, which implies reading. The longest entry over a path decides. |
| `Net` | Reaching the hosts: a name, a name and a port, `*.example.com`, an address or a CIDR. A name reaches only global addresses, not the loopback, a private network or the metadata service of a cloud. |
| `Exec` | Starting processes, which are outside the sandbox. |

`NoSandbox: true` runs the programs with every right of your process. Do not use it for the programs of a model.

The sandbox does not check what a tool does: a tool is your code, and does what it does for any caller. Check its arguments, as for the calls of the model.

orochi's guide to [running untrusted code](https://i2y.github.io/orochi/guide/safety/) has the rest: the time limits, the step budgets, memory, the sandbox, audit hooks, and what these controls do not cover.

## The limits

`ExecOptions.Limits` applies to each program. A zero field takes its default:

| Field | Default | Past it |
|---|---|---|
| `Timeout` | 30 seconds | The program is interrupted: `time`. A negative value is no limit but the context's. |
| `MaxSteps` | none | The program is interrupted: `steps`. |
| `MaxOutput` | 32 KiB in a Session, 1 MiB in an Executor of your own | The output past it is dropped and counted in `output_dropped`; the program goes on. It bounds `value` too. |
| `MaxToolCalls` | 1000 | The call fails with `ToolError`, and the program is interrupted: `tool_calls`. |
| `MaxConcurrentToolCalls` | 16 | A call from a thread of the program waits until another ends. |
| `MaxResultSize` | 64 MiB | The output and the results of the tool calls of a program, together. The program is interrupted: `result_size`. |

A limit that stops a program is in its `Result`, as an answer for the model. A program that runs past its `Timeout`:

```json
{"stop":"time","stdout":"","stderr":"",
 "exception":{"type":"KeyboardInterrupt","message":"",
   "traceback":"Traceback (most recent call last):\n  File \"<cell-1>\", line 1, in <module>\n    while True: pass\n                ^^^^\nKeyboardInterrupt\n"},
 "duration_ns":201646042,"steps":0,"tool_calls":0,"result_size":0,"process_memory":37482936}
```

Once a limit interrupts a program, its `finally` blocks, `except` clauses and `__exit__` methods have `CancelGrace` to clean up, a second by default, after which they are interrupted too.

The context of the call bounds the program as well. When the run of the agent is cancelled, or its deadline passes, the program stops, and the tool returns the error of the context instead of a `Result`, as the run is over.

## Calls at once

A program with threads can call tools from several of them at once. The tools of `CodeMode` follow what their framework says of them:

- A tool of Fantasy that is not `Parallel` runs alone: no other call runs beside it.
- In Eino, with `ExecuteSequentially` in the `ToolsNodeConfig`, the calls of a program wait for one another.

An `orochi.Tool` of your own can set `MaxConcurrent`, its calls at once, and `Mutating` and `Keys`, which keep a call that changes some state apart from the calls that touch it. orochi's guide to [running code from AI agents](https://i2y.github.io/orochi/guide/agents/#limits) explains them.

## A process for each session

By default the programs run in your process. With `Backend: orochi.ChildProcess`, each session runs in a child process instead, with the same API and the same `Result`. The child adds a memory limit of its own (`MemoryLimit`), a hard stop of work that cannot be interrupted, containment of a crash, and the confinement of the operating system: Landlock and seccomp on Linux, a Seatbelt profile on macOS.

```go
codemode.Config{ExecOptions: orochi.ExecOptions{
	Backend:     orochi.ChildProcess,
	MemoryLimit: 512 << 20, // 512 MiB for the process of each session
}}
```

The child is the `orochi` command, found in `PATH`, or your own program, which calls `orochi.ChildMain` first in `main`, named in `Command`. The tools still run in your process: the child calls them through a pipe.

When the child is killed or crashes, the `Result` has `"session_lost": true`, and the names of the session are gone; the next program starts a new one. orochi's guide has [a process for each session](https://i2y.github.io/orochi/guide/agents/#a-process-for-each-session) in full.

## Packages that are not there

orochi runs pure Python, with the standard library: NumPy and pandas are not there, and the description of the tool says so. A program that imports one anyway fails with `ModuleNotFoundError`, and its `Result` has a `hint` for the model, to use the standard library, such as `csv`, `statistics` and `collections`.
