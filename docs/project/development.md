# Development

## The layout

The repository has ten Go modules: the root module, `github.com/i2y/orochi-codemode`, with what the frameworks share, a module for each framework beside it, and `connectgo`, which gives Code Mode to Connect services.

| Directory | Module | Framework |
|---|---|---|
| `.` | `github.com/i2y/orochi-codemode` | (shared) |
| `eino` | `…/eino` | Eino |
| `adk` | `…/adk` | ADK Go |
| `genkitgo` | `…/genkitgo` | Genkit Go |
| `agentframework` | `…/agentframework` | Microsoft Agent Framework |
| `langchaingo` | `…/langchaingo` | LangChainGo |
| `charmfantasy` | `…/charmfantasy` | Fantasy |
| `anthropicsdk` | `…/anthropicsdk` | Anthropic SDK |
| `openaisdk` | `…/openaisdk` | OpenAI SDK |
| `connectgo` | `…/connectgo` | (Connect services, server side) |

The module of each framework finds the root module by a `replace` directive, `replace github.com/i2y/orochi-codemode => ../`, in its `go.mod`. There is no `go.work`. If a `go.work` in a directory above the repository is in the way, set `GOWORK=off`.

## Tests

The tests need no API key: they call the tools the way the framework does, most of them with a scripted model. Run those of every module:

```console
$ for mod in $(find . -name go.mod -not -path './.git/*' | sort); do
    (cd "$(dirname "$mod")" && go vet ./... && go test ./...) || break
  done
```

The CI, in `.github/workflows/test.yml`, runs `gofmt` and this loop, on Linux and on macOS.

The tests of `connectgo` serve the services of `connectgo/internal/proto`. Their generated code and their descriptor image are in the repository. After a change to a `.proto`, write them again with [buf](https://buf.build), which runs the generators of the versions in `connectgo/go.mod`:

```console
$ cd connectgo/internal && buf generate && buf build -o ../testdata/api.binpb
```

## The documentation

The site is built by [Zensical](https://zensical.org), as orochi's is. The pages are in `docs/`, and the site's configuration is `zensical.toml`.

```console
$ uvx --from zensical==0.1.6 zensical serve   # preview at http://localhost:8000
$ uvx --from zensical==0.1.6 zensical build   # write the site to site/
```

The workflow `.github/workflows/docs.yml` builds the site and publishes it to GitHub Pages, at https://i2y.github.io/orochi-codemode/, when `docs/` or `zensical.toml` changes on `main`, while the repository is public: a site on GitHub Pages is public. It can be run by hand too, from the Actions tab.

## A release

A module of a framework needs a tagged root module, as `go get` does not follow the `replace` directives. A release therefore goes in two steps:

1. Tag the root module, such as `v0.1.0`.
2. In each module of a framework, require that version of the root module and drop the `replace` directive. Commit, and tag each module with its directory, such as `eino/v0.1.0`.

Since v0.1.0, the modules of the frameworks require the tagged root module, and their tests use it. To try a change of the root module in them before it is released, make a workspace of the modules, which git ignores:

```console
$ go work init . ./adk ./agentframework ./anthropicsdk ./charmfantasy ./connectgo ./eino ./genkitgo ./langchaingo ./openaisdk
```
