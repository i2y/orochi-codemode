# Install

Each framework has a Go module of its own, so that a program gets only the framework that it uses:

| Framework | Module |
|---|---|
| [Eino](../frameworks/eino.md) | `github.com/i2y/orochi-codemode/eino` |
| [ADK Go](../frameworks/adk.md) (v2) | `github.com/i2y/orochi-codemode/adk` |
| [Genkit Go](../frameworks/genkit.md) | `github.com/i2y/orochi-codemode/genkitgo` |
| [Microsoft Agent Framework](../frameworks/agent-framework.md) | `github.com/i2y/orochi-codemode/agentframework` |
| [LangChainGo](../frameworks/langchaingo.md) | `github.com/i2y/orochi-codemode/langchaingo` |
| [Fantasy](../frameworks/fantasy.md) | `github.com/i2y/orochi-codemode/charmfantasy` |
| [Anthropic SDK](../frameworks/anthropic.md) | `github.com/i2y/orochi-codemode/anthropicsdk` |
| [OpenAI SDK](../frameworks/openai.md) | `github.com/i2y/orochi-codemode/openaisdk` |

The module for [Connect services](../server/connect.md), which gives Code Mode to an API that you serve, as an MCP server, is `github.com/i2y/orochi-codemode/connectgo`.

Add the module of your framework, and orochi, whose `ExecOptions` configure the programs:

```console
$ go get github.com/i2y/orochi-codemode/eino github.com/i2y/orochi
```

The module of a framework requires the framework and the root module, `github.com/i2y/orochi-codemode`, which has what the modules share.

!!! note "Before the first release"
    orochi-codemode has no release yet, and `go get` works from the first one. Until then, the modules of the frameworks find the root module by a `replace` directive in their `go.mod`, which `go get` does not follow.

## Requirements

- Go 1.27 or later, as orochi needs.
- orochi v0.10.2 or later, which each module requires.
- The current major version of the framework, such as v2 of ADK Go. [Frameworks](../frameworks/index.md) lists the versions that the modules are tested with.

## The standard library

The programs get Python's standard library from `ExecOptions.Stdlib`. orochi embeds it in the package `github.com/i2y/orochi/stdlib`:

```go
import "github.com/i2y/orochi/stdlib"

cfg := codemode.Config{ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS}}
```

The modules of orochi-codemode do not import it themselves, so that a program can embed a smaller one instead, made with orochi's `cmd/orochi-stdlib`. orochi's guide to [the standard library](https://i2y.github.io/orochi/guide/stdlib/) explains how, and [how much each adds to a binary](https://i2y.github.io/orochi/guide/stdlib/#how-much-it-adds-to-your-binary).
