// Package eino gives the agents of Eino Code Mode with orochi: instead of
// calling its tools one at a time, the model writes a Python program that calls
// them as functions, and only what the program returns goes back to the model.
//
//	mw, err := eino.CodeMode(ctx, &eino.Config{
//		ToolsNodeConfig: compose.ToolsNodeConfig{Tools: tools},
//		ExecOptions:     orochi.ExecOptions{Stdlib: stdlib.FS},
//	})
//	agent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
//		// ...
//		Handlers: []adk.ChatModelAgentMiddleware{mw},
//	})
//
// Each run of the agent has a Session of its own, so that no run sees the names
// that the programs of another define.
//
// NewTool makes the tool from an orochi.Executor instead, whose
// ExecOptions.Tools are the functions.
//
// # Callbacks and middleware
//
// Each call that a program makes goes through a compose.ToolsNode, as the calls
// of a model do. Eino's callbacks see it without more configuration. The
// middleware of the agent does not: an agent does not tell its handlers about
// one another. Middleware that logs, counts or refuses tool calls must therefore
// be in Config too, in ToolCallMiddlewares or in Handlers, or the programs go
// around it. The ID of such a call is the ID of the call of the code tool, a
// slash and a number.
//
// The calls are made with Invoke. For a tool that is both an InvokableTool and a
// StreamableTool, that uses the Invokable part of a middleware.
//
// # Tools that act on the agent
//
// A tool or a middleware that interrupts the agent, to ask a person for
// approval, cannot do so in the middle of a program: the call fails in the
// program. Give such tools to the agent itself, and also those that end the
// agent or transfer to another.
//
// Its guide is at https://i2y.github.io/orochi-codemode/frameworks/eino/.
package eino

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
	"github.com/i2y/orochi"

	codemode "github.com/i2y/orochi-codemode"
)

// NewTool returns the tool that runs Python programs in e and answers with
// their Results in JSON. The names that a program defines stay for the next.
// Tell the model of the functions of e's ExecOptions.Tools in opts.Description,
// such as with codemode.Describe; without one, the tool describes a program
// with no functions.
func NewTool(e *orochi.Executor, opts codemode.Options) tool.InvokableTool {
	return &codeTool{
		info: codeInfo(cmp.Or(opts.Name, codemode.Name), cmp.Or(opts.Description, codemode.Describe("", nil))),
		run:  func(ctx context.Context, code string) (string, error) { return codemode.Run(ctx, e, code) },
	}
}

func codeInfo(name, description string) *schema.ToolInfo {
	return &schema.ToolInfo{
		Name: name,
		Desc: description,
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"code": {Type: schema.String, Desc: codemode.CodeDescription, Required: true},
		}),
	}
}

// Config configures CodeMode.
type Config = TypedConfig[*schema.Message]

// TypedConfig configures TypedCodeMode.
type TypedConfig[M adk.MessageType] struct {
	// ToolsNodeConfig has the Tools that programs call, which the model does
	// not see as tools of its own, and what applies to each of their calls, as
	// in the ToolsConfig of an agent. With ExecuteSequentially, the calls of a
	// program with threads wait for one another.
	compose.ToolsNodeConfig
	// Handlers are the handlers of the agent whose Wrap...ToolCall methods
	// apply to the calls of programs. Their other methods are not used here.
	Handlers []adk.TypedChatModelAgentMiddleware[M]
	// Options name and describe the tool. Without a Description, the tool
	// describes the functions of the Tools.
	codemode.Options
	// ExecOptions are those of the Session of each run: its sandbox, limits,
	// standard library and backend. The Tools come after its Tools.
	ExecOptions orochi.ExecOptions
}

// CodeMode returns the middleware that gives each run of an agent the tool
// whose programs call the Tools of config.
func CodeMode(ctx context.Context, config *Config) (adk.ChatModelAgentMiddleware, error) {
	return TypedCodeMode(ctx, config)
}

// TypedCodeMode is CodeMode for an agent of either message type.
func TypedCodeMode[M adk.MessageType](ctx context.Context, config *TypedConfig[M]) (adk.TypedChatModelAgentMiddleware[M], error) {
	if config == nil || len(config.Tools) == 0 {
		return nil, errors.New("eino: Config has no Tools")
	}
	p := &plan{exec: config.ExecOptions, sequential: config.ExecuteSequentially}
	for _, t := range config.Tools {
		info, err := t.Info(ctx)
		if err != nil {
			return nil, fmt.Errorf("eino: the info of a tool: %w", err)
		}
		_, enhanced := t.(tool.EnhancedInvokableTool)
		_, enhancedStream := t.(tool.EnhancedStreamableTool)
		if enhanced || enhancedStream {
			return nil, fmt.Errorf("eino: tool %q returns more than text; give it to the agent itself", info.Name)
		}
		one := spec{name: info.Name, desc: info.Desc}
		params, err := info.ParamsOneOf.ToJSONSchema()
		if err != nil {
			return nil, fmt.Errorf("eino: the parameters of tool %q: %w", info.Name, err)
		}
		if params != nil {
			if one.params, err = json.Marshal(params); err != nil {
				return nil, fmt.Errorf("eino: the parameters of tool %q: %w", info.Name, err)
			}
		}
		p.tools = append(p.tools, one)
	}
	nc := config.ToolsNodeConfig
	nc.ToolCallMiddlewares = slices.Clone(nc.ToolCallMiddlewares)
	for _, h := range config.Handlers {
		nc.ToolCallMiddlewares = append(nc.ToolCallMiddlewares, wrapWith(h))
	}
	var err error
	if p.node, err = compose.NewToolNode(ctx, &nc); err != nil {
		return nil, fmt.Errorf("eino: %w", err)
	}
	// A Session that runs nothing checks the tools and describes them.
	s, err := p.newSession()
	if err != nil {
		return nil, err
	}
	description := s.run.Describe()
	s.close()
	p.info = codeInfo(cmp.Or(config.Name, codemode.Name), cmp.Or(config.Description, description))
	return &middleware[M]{plan: p}, nil
}

// wrapWith is the part of h that wraps tool calls.
func wrapWith[M adk.MessageType](h adk.TypedChatModelAgentMiddleware[M]) compose.ToolMiddleware {
	return compose.ToolMiddleware{
		Invokable: func(next compose.InvokableToolEndpoint) compose.InvokableToolEndpoint {
			return func(ctx context.Context, in *compose.ToolInput) (*compose.ToolOutput, error) {
				run, err := h.WrapInvokableToolCall(ctx, func(ctx context.Context, args string, opts ...tool.Option) (string, error) {
					out, err := next(ctx, &compose.ToolInput{Name: in.Name, CallID: in.CallID, Arguments: args, CallOptions: opts})
					if err != nil {
						return "", err
					}
					return out.Result, nil
				}, &adk.ToolContext{Name: in.Name, CallID: in.CallID})
				if err != nil {
					return nil, err
				}
				res, err := run(ctx, in.Arguments, in.CallOptions...)
				if err != nil {
					return nil, err
				}
				return &compose.ToolOutput{Result: res}, nil
			}
		},
		Streamable: func(next compose.StreamableToolEndpoint) compose.StreamableToolEndpoint {
			return func(ctx context.Context, in *compose.ToolInput) (*compose.StreamToolOutput, error) {
				run, err := h.WrapStreamableToolCall(ctx, func(ctx context.Context, args string, opts ...tool.Option) (*schema.StreamReader[string], error) {
					out, err := next(ctx, &compose.ToolInput{Name: in.Name, CallID: in.CallID, Arguments: args, CallOptions: opts})
					if err != nil {
						return nil, err
					}
					return out.Result, nil
				}, &adk.ToolContext{Name: in.Name, CallID: in.CallID})
				if err != nil {
					return nil, err
				}
				res, err := run(ctx, in.Arguments, in.CallOptions...)
				if err != nil {
					return nil, err
				}
				return &compose.StreamToolOutput{Result: res}, nil
			}
		},
	}
}

// spec is a tool of Config as a program calls it.
type spec struct {
	name, desc string
	params     json.RawMessage
}

// plan is what the sessions of a Config share.
type plan struct {
	info       *schema.ToolInfo
	tools      []spec
	exec       orochi.ExecOptions
	node       *compose.ToolsNode
	sequential bool
}

// session is the Session of one run of the agent, whose Executor starts at
// the first program.
type session struct {
	plan   *plan
	run    *codemode.Session
	closed atomic.Bool

	callMu sync.Mutex
	calls  int

	turn sync.Mutex // held by a call when the plan is sequential
}

// testHookSession, which only the tests set, sees each session that a run
// of an agent gets.
var testHookSession func(*session)

func (p *plan) newSession() (*session, error) {
	s := &session{plan: p}
	opts := p.exec
	opts.Tools = slices.Clone(opts.Tools)
	for _, t := range p.tools {
		name := t.name
		ot, err := codemode.Tool(t.name, t.desc, t.params, func(ctx context.Context, args string) (string, error) {
			return s.call(ctx, name, args)
		})
		if err != nil {
			return nil, fmt.Errorf("eino: %w", err)
		}
		opts.Tools = append(opts.Tools, ot)
	}
	run, err := codemode.NewSession(opts)
	if err != nil {
		return nil, fmt.Errorf("eino: %w", err)
	}
	s.run = run
	return s, nil
}

func (s *session) close() {
	s.closed.Store(true)
	s.run.Close()
}

// call makes a call of a program as the ToolsNode of an agent makes a call of
// the model.
func (s *session) call(ctx context.Context, name, args string) (string, error) {
	s.callMu.Lock()
	s.calls++
	id := fmt.Sprintf("%s/%d", compose.GetToolCallID(ctx), s.calls)
	s.callMu.Unlock()
	if s.plan.sequential {
		s.turn.Lock()
		defer s.turn.Unlock()
	}
	out, err := s.plan.node.Invoke(ctx, schema.AssistantMessage("", []schema.ToolCall{
		{ID: id, Function: schema.FunctionCall{Name: name, Arguments: args}},
	}))
	if err != nil {
		if interrupts(err) {
			return "", errors.New("this call needs the approval of a person, which a program cannot wait for; it did not finish")
		}
		// The program knows which tool it called.
		return "", errors.New(strings.TrimPrefix(err.Error(), fmt.Sprintf("failed to invoke tool[name:%s id:%s]: ", name, id)))
	}
	return out[0].Content, nil
}

// interrupts reports whether err asks Eino to interrupt the agent.
func interrupts(err error) bool {
	if _, ok := compose.IsInterruptRerunError(err); ok {
		return true
	}
	_, ok := compose.ExtractInterruptInfo(err)
	return ok
}

// middleware adds a code tool with a session of its own to each run.
type middleware[M adk.MessageType] struct {
	*adk.TypedBaseChatModelAgentMiddleware[M]
	plan *plan
}

type sessionKey struct{ plan *plan }

func (m *middleware[M]) BeforeAgent(ctx context.Context, runCtx *adk.ChatModelAgentContext) (context.Context, *adk.ChatModelAgentContext, error) {
	if runCtx == nil {
		return ctx, runCtx, nil
	}
	s, err := m.plan.newSession()
	if err != nil {
		return ctx, runCtx, err
	}
	if testHookSession != nil {
		testHookSession(s)
	}
	ct := &codeTool{info: m.plan.info, run: s.run.Run}
	// A run that fails does not reach AfterAgent: its session ends with its
	// context or, at the latest, when the garbage collector finds that nothing
	// uses the tool.
	stop := context.AfterFunc(ctx, s.close)
	runtime.AddCleanup(ct, func(s *session) { stop(); go s.close() }, s)
	next := *runCtx
	next.Tools = append(slices.Clone(runCtx.Tools), ct)
	return context.WithValue(ctx, sessionKey{m.plan}, s), &next, nil
}

func (m *middleware[M]) AfterAgent(ctx context.Context, _ *adk.TypedChatModelAgentState[M]) (context.Context, error) {
	if s, ok := ctx.Value(sessionKey{m.plan}).(*session); ok {
		s.close()
	}
	return ctx, nil
}

// codeTool is the tool that the model calls.
type codeTool struct {
	info *schema.ToolInfo
	run  func(ctx context.Context, code string) (string, error)
}

func (c *codeTool) Info(context.Context) (*schema.ToolInfo, error) { return c.info, nil }

// InvokableRun runs a program. What goes wrong in the program is a result for
// the model, which can correct it; an error would end the agent.
func (c *codeTool) InvokableRun(ctx context.Context, args string, _ ...tool.Option) (string, error) {
	defer runtime.KeepAlive(c)
	code, err := codemode.Code(args)
	if err != nil {
		b, _ := json.Marshal(map[string]string{"error": err.Error()})
		return string(b), nil
	}
	return c.run(ctx, code)
}
