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

The other modules require a tagged version of the root module in their `go.mod`, as the programs that use them do, so their tests run with that version and not with the code in `.`. To test them with a change of the root module, [make a workspace](#a-change-of-the-root-module). The repository has no `go.work` of its own. If one in a directory above it is in the way, set `GOWORK=off`.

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

## A change of the root module

To try a change of the root module in the other modules before it is released, make a workspace of the modules, which git ignores:

```console
$ go work init . ./adk ./agentframework ./anthropicsdk ./charmfantasy ./connectgo ./eino ./genkitgo ./langchaingo ./openaisdk
```

While the `go.work` is there, the modules use the code in `.`. Set `GOWORK=off` to test them with the tagged version that they require, as the CI does.

## A release

The other modules require the root module by its tag, so a release goes in two steps:

1. When the changes are on `main` and the CI has passed, tag the root module, such as `v0.2.1`.
2. In each of the other modules, require that version of the root module:

    ```console
    $ for dir in adk agentframework anthropicsdk charmfantasy connectgo eino genkitgo langchaingo openaisdk; do
        (cd "$dir" && GOWORK=off go get github.com/i2y/orochi-codemode@v0.2.1 && GOWORK=off go mod tidy) || break
      done
    ```

    Name the version on the home page and the install page too. When this is on `main` and the CI has passed, tag the commit once for each module, with its directory, such as `eino/v0.2.1`.

A tag that is pushed stays as it is: the module proxy keeps the version, so a mistake needs a new version.
