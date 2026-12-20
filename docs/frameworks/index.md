# Frameworks

orochi-codemode fits Code Mode to each framework of orochi's [guide to agent frameworks](https://i2y.github.io/orochi/guide/frameworks/), and to Charm's Fantasy. Each has a Go module of its own, so that a program gets only the framework that it uses.

| Framework | Module | `CodeMode` takes | `CodeMode` gives |
|---|---|---|---|
| [Eino](eino.md) | `…/eino` | the tools of a `compose.ToolsNodeConfig` | a middleware of the agent |
| [ADK Go](adk.md) | `…/adk` | function tools, such as `functiontool.New` makes | a `Toolset`, with a `Plugin` for the runner |
| [Genkit Go](genkit.md) | `…/genkitgo` | `ai.Tool` | an `ai.Tool` and a `codemode.Session` |
| [Microsoft Agent Framework](agent-framework.md) | `…/agentframework` | `tool.FuncTool` | a middleware of the agent |
| [LangChainGo](langchaingo.md) | `…/langchaingo` | `tools.Tool` | a `tools.Tool` and a `codemode.Session` |
| [Fantasy](fantasy.md) | `…/charmfantasy` | `fantasy.AgentTool`, and the model and options of the agent | a `fantasy.Agent` |
| [Anthropic SDK](anthropic.md) | `…/anthropicsdk` | `anthropic.BetaTool`, as the SDK's tool runner runs | a `CodeTool` and a `codemode.Session` |
| [OpenAI SDK](openai.md) | `…/openaisdk` | (none: the SDK has no tool type that holds a Go function) | |

`…` is `github.com/i2y/orochi-codemode`.

## Two ways in each

- **`CodeMode`** makes `run_python` from the tools that the agent already has. The programs call them in place of the model, and the model sees `run_python` instead of them. [Tools as Python functions](../guide/tools.md) says how a tool becomes a function.
- **`NewTool`** makes `run_python` from an `orochi.Executor`. The programs call the Go functions of its `ExecOptions.Tools`. [From an Executor](../guide/executor.md) shows it.

A tool that a program cannot call, such as one that asks a person for approval, stays with the agent, beside `run_python`.

## The versions

The modules are tested with these versions, the current ones when they were written:

| Framework | Module | Version |
|---|---|---|
| Eino | `github.com/cloudwego/eino` | v0.9.24 |
| ADK Go | `google.golang.org/adk/v2` | v2.10.0 |
| Genkit Go | `github.com/firebase/genkit/go` | v1.15.0 |
| Microsoft Agent Framework | `github.com/microsoft/agent-framework-go` | v0.4.0 |
| LangChainGo | `github.com/tmc/langchaingo` | v0.1.18 |
| Fantasy | `charm.land/fantasy` | v0.48.6 |
| Anthropic SDK | `github.com/anthropics/anthropic-sdk-go` | v1.84.0 |
| OpenAI SDK | `github.com/openai/openai-go/v4` | v4.12.0 |

The tests of each module need no API key: they call the tools the way the framework does, most of them with a scripted model.
