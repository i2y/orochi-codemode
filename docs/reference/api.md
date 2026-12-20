# Go API

The root package, `github.com/i2y/orochi-codemode`, has what the frameworks share. The package of each framework, beside it, makes a tool of the framework from an `orochi.Executor` (`NewTool`) or from the tools of the agent (`CodeMode`).

## Package codemode

```go
import codemode "github.com/i2y/orochi-codemode"
```

### Constants

```go
const Name = "run_python"
```

The name of the tool, as in orochi's guide to agent frameworks.

```go
const InputSchema = `{"type":"object","properties":{"code":{"type":"string","description":"The Python program to run."}},"required":["code"]}`
const CodeDescription = "The Python program to run."
```

The JSON Schema of the arguments of the tool, and the description of its one argument, `code`.

```go
const DefaultMaxOutput = 32 << 10
```

The `Limits.MaxOutput` of a Session whose `ExecOptions` have none. It is smaller than that of orochi, 1 MiB, as the output goes into the context of the model.

### Options and Config

```go
type Options struct {
	Name        string // the name of the tool; empty is Name
	Description string // what the tool does, for the model
}
```

`Options` name and describe the tool. When `Description` is empty, `NewTool` takes `Describe("", nil)`, and `CodeMode` describes the tools that it gives the programs.

```go
type Config struct {
	Options
	ExecOptions orochi.ExecOptions
}
```

`Config` configures `CodeMode`: the tool, and the `ExecOptions` of the Session in which its programs run: their sandbox, limits, standard library and backend. The tools of the agent come after `ExecOptions.Tools`.

### Session

```go
func NewSession(opts orochi.ExecOptions) (*Session, error)
func (s *Session) Describe() string
func (s *Session) Run(ctx context.Context, code string) (string, error)
func (s *Session) Close() error
```

A `Session` runs the programs of one conversation in an Executor, so that the names that a program defines stay for the next. The Executor starts at the first program, and a Session that runs none costs little. The methods may be called from any goroutine, and the programs run one at a time.

- `NewSession` returns a Session whose Executor has `opts`, with `DefaultMaxOutput` for a `MaxOutput` of 0. It checks the tools: a tool without a name or a `Call`, or two tools of one Python name, are an error.
- `Describe` returns the description of the tool whose programs the Session runs.
- `Run` runs a program, as the function `Run` does.
- `Close` ends the session, and the program that it runs.

### Functions

```go
func Run(ctx context.Context, e *orochi.Executor, code string) (string, error)
```

`Run` runs `code` in `e` and returns its `Result` in JSON, the answer of the tool to the model. What goes wrong in the program, a limit included, is in the `Result`. The error is for a `ctx` that ended, and for an Executor that cannot run code, such as a closed one.

```go
func Describe(module string, tools []orochi.Tool) string
```

`Describe` returns the description of the tool for the model: what a program can do, and the functions that it can import from `module` ("tools" when empty). A tool whose `Description` does not start with its signature gets one, made of its `Params`.

```go
func Tool(name, description string, params json.RawMessage,
	call func(ctx context.Context, args string) (string, error)) (orochi.Tool, error)
```

`Tool` returns the `orochi.Tool` by which a program calls a tool of any framework. `call` gets the arguments as a JSON object, which `params`, a JSON Schema, describes. A panic in `call` is the error of the call. The Python name is `name`, or the closest identifier to it, and the `Description` is the signature in Python, then `description` and a line for each parameter that has a description. [Tools as Python functions](../guide/tools.md) has the rules.

```go
func Code(args string) (string, error)
type Input struct {
	Code string `json:"code"`
}
```

`Code` returns the program in `args`, the arguments of the tool in JSON. `Input` is those arguments.

## The packages of the frameworks

Each package has the same two ways, and `Tool`, which makes the `orochi.Tool` of one tool of the framework, as `CodeMode` does for each.

### eino

```go
import "github.com/i2y/orochi-codemode/eino"

func CodeMode(ctx context.Context, config *Config) (adk.ChatModelAgentMiddleware, error)
func TypedCodeMode[M adk.MessageType](ctx context.Context, config *TypedConfig[M]) (adk.TypedChatModelAgentMiddleware[M], error)
func NewTool(e *orochi.Executor, opts codemode.Options) tool.InvokableTool

type Config = TypedConfig[*schema.Message]
type TypedConfig[M adk.MessageType] struct {
	compose.ToolsNodeConfig
	Handlers []adk.TypedChatModelAgentMiddleware[M]
	codemode.Options
	ExecOptions orochi.ExecOptions
}
```

`ToolsNodeConfig` has the `Tools` that the programs call, and what applies to their calls. `Handlers` are the handlers of the agent whose `Wrap...ToolCall` methods apply to the calls of the programs.

[Eino](../frameworks/eino.md)

### adk

```go
import "github.com/i2y/orochi-codemode/adk"

func CodeMode(tools []tool.Tool, cfg codemode.Config) (*Toolset, error)
func (ts *Toolset) Name() string
func (ts *Toolset) Tools(ctx agent.ReadonlyContext) ([]tool.Tool, error)
func (ts *Toolset) Plugin() *plugin.Plugin
func NewTool(e *orochi.Executor, opts codemode.Options) (tool.Tool, error)
func Tool(t tool.Tool) (orochi.Tool, error)
```

[ADK Go](../frameworks/adk.md)

### genkitgo

```go
import "github.com/i2y/orochi-codemode/genkitgo"

func CodeMode(tools []ai.Tool, cfg codemode.Config) (ai.Tool, *codemode.Session, error)
func NewTool(e *orochi.Executor, opts codemode.Options) ai.Tool
func Tool(t ai.Tool) (orochi.Tool, error)
```

[Genkit Go](../frameworks/genkit.md)

### agentframework

```go
import "github.com/i2y/orochi-codemode/agentframework"

func CodeMode(tools []tool.Tool, cfg codemode.Config) (agent.Middleware, error)
func NewTool(e *orochi.Executor, opts codemode.Options) (tool.FuncTool, error)
func Tool(t tool.Tool) (orochi.Tool, error)
```

[Microsoft Agent Framework](../frameworks/agent-framework.md)

### langchaingo

```go
import "github.com/i2y/orochi-codemode/langchaingo"

func CodeMode(ts []tools.Tool, cfg codemode.Config) (tools.Tool, *codemode.Session, error)
func NewTool(e *orochi.Executor, opts codemode.Options) tools.Tool
func Tool(t tools.Tool) (orochi.Tool, error)
```

[LangChainGo](../frameworks/langchaingo.md)

### charmfantasy

```go
import "github.com/i2y/orochi-codemode/charmfantasy"

func CodeMode(model fantasy.LanguageModel, tools []fantasy.AgentTool, cfg codemode.Config,
	opts ...fantasy.AgentOption) (fantasy.Agent, error)
func NewTool(e *orochi.Executor, opts codemode.Options) fantasy.AgentTool
func Tool(t fantasy.AgentTool) (orochi.Tool, error)
```

[Fantasy](../frameworks/fantasy.md)

### anthropicsdk

```go
import "github.com/i2y/orochi-codemode/anthropicsdk"

func CodeMode(tools []anthropic.BetaTool, cfg codemode.Config) (*CodeTool, *codemode.Session, error)
func NewTool(e *orochi.Executor, opts codemode.Options) *CodeTool
func Tool(t anthropic.BetaTool) (orochi.Tool, error)

// CodeTool is an anthropic.BetaTool, for the SDK's tool runner...
func (t *CodeTool) Name() string
func (t *CodeTool) Description() string
func (t *CodeTool) InputSchema() anthropic.BetaToolInputSchemaParam
func (t *CodeTool) Execute(ctx context.Context, input json.RawMessage) ([]anthropic.BetaToolResultBlockParamContentUnion, error)

// ...and a tool of the Messages API.
func (t *CodeTool) Param() anthropic.ToolUnionParam
func (t *CodeTool) Run(ctx context.Context, use anthropic.ToolUseBlock) (anthropic.ContentBlockParamUnion, error)
```

[Anthropic SDK](../frameworks/anthropic.md)

### openaisdk

```go
import "github.com/i2y/orochi-codemode/openaisdk"

func NewTool(e *orochi.Executor, opts codemode.Options) *CodeTool
func (t *CodeTool) Param() responses.ToolUnionParam
func (t *CodeTool) Run(ctx context.Context, call responses.ResponseFunctionToolCall) (responses.ResponseInputItemUnionParam, error)
```

[OpenAI SDK](../frameworks/openai.md)

## Package connectgo

```go
import "github.com/i2y/orochi-codemode/connectgo"

func NewHandler(cfg Config, sources ...Source) (http.Handler, error)
func NewServer(cfg Config, sources ...Source) (*mcp.Server, error)

func Server(server *connect.Server) Source
func Remote(client *connect.Client, files *protoregistry.Files, services ...protoreflect.FullName) (Source, error)
func OpenAPI(ctx context.Context, apis ...API) (Source, error)
func ReadCatalog(data []byte) ([]API, error) // the schema_sources of mcpizer
func MCPTools(ctx context.Context, session *mcp.ClientSession, prefix string) ([]orochi.Tool, error)
func FilesFromSet(set []byte) (*protoregistry.Files, error)
func FromProgram(ctx context.Context) bool

type Config struct {
	ExecOptions    orochi.ExecOptions   // of the Python sessions; its Tools are functions of the API
	Files          *protoregistry.Files // descriptors with comments
	MaxMessages    int                  // of a stream without a limit; 0 is DefaultMaxMessages
	Implementation *mcp.Implementation  // nil is "connect-codemode"
	SessionTimeout time.Duration        // 0 is DefaultSessionTimeout; less than 0 is none
}

type Source struct {
	Client *connect.Client
	Specs  []connect.Spec
	Header []string // of the MCP request, that each call carries
	// and, from OpenAPI, the operations of REST APIs
}

type API struct {
	Name     string       // begins the names of the operations; "" is the title in snake case
	Location string       // a URL, a file, or github://owner/repo/path[@ref]
	Document []byte       // the document, when it is not read from Location
	Server   string       // the base URL of the calls; "" is the first server of the document
	Header   http.Header  // on each call, and on the requests for the document to the origin of Server
	Client   *http.Client // nil is http.DefaultClient
}

const (
	SearchTool            = "search"
	ExecuteTool           = "execute"
	DefaultModule         = "api"
	DefaultMaxMessages    = 1000
	DefaultSessionTimeout = 30 * time.Minute
)
```

[Connect services](../server/connect.md)

## orochi

The `ExecOptions`, `Limits`, `Tool` and `Result` of the programs are orochi's. Its [Go API reference](https://i2y.github.io/orochi/go-api/) has every field.
