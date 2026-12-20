// Package adk gives the agents of ADK Go, Google's Agent Development Kit (v2),
// Code Mode with orochi: a tool that runs a Python program, in which the model
// calls Go functions, or the other tools of the agent, as Python functions.
//
// NewTool makes the tool from an orochi.Executor, whose ExecOptions.Tools are
// the functions. CodeMode makes a Toolset that gives each invocation of the
// runner the tool, with function tools of ADK, such as those that
// functiontool.New makes, as the functions.
//
// Its guide is at https://i2y.github.io/orochi-codemode/frameworks/adk/.
package adk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/i2y/orochi"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/plugin"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/adk/v2/tool/toolconfirmation"
	"google.golang.org/genai"

	codemode "github.com/i2y/orochi-codemode"
)

// input is the arguments of the tool.
type input struct {
	Code string `json:"code" jsonschema:"The Python program to run."`
}

// agentKey is the key of the agent.Context of the call of the tool in the
// context of its program, where the tools of CodeMode find it.
type agentKey struct{}

// NewTool returns the tool that runs Python programs in e and answers with
// their Results. The names that a program defines stay for the next. Tell the
// model of the functions of e's ExecOptions.Tools in opts.Description, such as
// with codemode.Describe; without one, the tool describes a program with no
// functions.
func NewTool(e *orochi.Executor, opts codemode.Options) (tool.Tool, error) {
	return newTool(opts, codemode.Describe("", nil), func(ctx context.Context, code string) (string, error) {
		return codemode.Run(ctx, e, code)
	})
}

func newTool(opts codemode.Options, description string, run func(context.Context, string) (string, error)) (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name:        cmp.Or(opts.Name, codemode.Name),
		Description: cmp.Or(opts.Description, description),
	}, func(ctx agent.Context, in input) (map[string]any, error) {
		text, err := run(context.WithValue(ctx, agentKey{}, ctx), in.Code)
		if err != nil {
			return nil, err
		}
		var res map[string]any
		if err := json.Unmarshal([]byte(text), &res); err != nil {
			return nil, err
		}
		return res, nil
	})
}

// testHookSession, when set, sees the Session of each invocation.
var testHookSession func(*codemode.Session)

// plugins numbers the plugins of the Toolsets, as the plugins of a runner need
// names of their own.
var plugins atomic.Int64

// CodeMode returns the Toolset whose one tool runs Python programs that call
// tools as Python functions. Each invocation of the runner has a Session of its
// own, which closes when the invocation ends or fails, so the names that a
// program defines stay for the next programs of the invocation, and no other
// invocation sees them.
//
// Give the agent the Toolset, in llmagent.Config.Toolsets, in place of tools,
// and keep with the agent those that Tool refuses. Add the Plugin of the
// Toolset to the runner, in runner.Config.PluginConfig: it opens and closes the
// Sessions, and without it the invocations of the agent fail.
func CodeMode(tools []tool.Tool, cfg codemode.Config) (*Toolset, error) {
	opts := cfg.ExecOptions
	opts.Tools = slices.Clone(opts.Tools)
	for _, t := range tools {
		ot, err := Tool(t)
		if err != nil {
			return nil, err
		}
		opts.Tools = append(opts.Tools, ot)
	}
	// A Session that runs nothing checks the tools and gives the description,
	// without an interpreter.
	s, err := codemode.NewSession(opts)
	if err != nil {
		return nil, err
	}
	description := s.Describe()
	s.Close()
	if _, err := newTool(cfg.Options, description, nil); err != nil {
		return nil, err
	}
	ts := &Toolset{opts: opts, options: cfg.Options, description: description, runs: map[string]*run{}}
	ts.plugin, err = plugin.New(plugin.Config{
		Name: fmt.Sprintf("orochi-codemode-%d", plugins.Add(1)),
		BeforeRunCallback: func(ic agent.InvocationContext) (*genai.Content, error) {
			return nil, ts.open(ic.InvocationID())
		},
		AfterRunCallback: func(ic agent.InvocationContext) { ts.release(ic.InvocationID()) },
	})
	if err != nil {
		return nil, err
	}
	return ts, nil
}

// Toolset is the tool.Toolset that CodeMode returns.
type Toolset struct {
	opts        orochi.ExecOptions
	options     codemode.Options
	description string
	plugin      *plugin.Plugin

	mu   sync.Mutex
	runs map[string]*run
}

var _ tool.Toolset = (*Toolset)(nil)

// run is the Session of an invocation, and the tool that runs programs in it.
type run struct {
	session *codemode.Session
	tool    tool.Tool
	// users is the number of the runs of the runner in the invocation that
	// have not ended. An invocation that waits for an answer, such as a
	// confirmation, goes on in a run of its own, which can start before the
	// first has ended.
	users int
}

// Name returns the name of the Toolset.
func (ts *Toolset) Name() string { return "orochi-codemode" }

// Tools returns the tool of the invocation of ctx.
func (ts *Toolset) Tools(ctx agent.ReadonlyContext) ([]tool.Tool, error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	r := ts.runs[ctx.InvocationID()]
	if r == nil {
		return nil, errors.New("adk: the invocation has no Session: add the Plugin of the Toolset to the runner, in runner.Config.PluginConfig")
	}
	return []tool.Tool{r.tool}, nil
}

// Plugin returns the plugin of the runner that opens the Session of each
// invocation and closes it when the invocation ends.
func (ts *Toolset) Plugin() *plugin.Plugin { return ts.plugin }

// open starts a run of the invocation id, and opens its Session in its first.
func (ts *Toolset) open(id string) error {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	r := ts.runs[id]
	if r == nil {
		s, err := codemode.NewSession(ts.opts)
		if err != nil {
			return err
		}
		t, err := newTool(ts.options, ts.description, s.Run)
		if err != nil {
			s.Close()
			return err
		}
		r = &run{session: s, tool: t}
		ts.runs[id] = r
		if testHookSession != nil {
			testHookSession(s)
		}
	}
	r.users++
	return nil
}

// release ends a run of the invocation id, and closes its Session after its
// last.
func (ts *Toolset) release(id string) {
	ts.mu.Lock()
	r := ts.runs[id]
	if r == nil {
		ts.mu.Unlock()
		return
	}
	if r.users--; r.users > 0 {
		ts.mu.Unlock()
		return
	}
	delete(ts.runs, id)
	ts.mu.Unlock()
	r.session.Close()
}

// functionTool is the method set by which ADK runs a function tool.
type functionTool interface {
	tool.Tool
	Declaration() *genai.FunctionDeclaration
	Run(ctx agent.Context, args any) (map[string]any, error)
}

// Tool returns the orochi.Tool by which a program calls t, a function tool
// that runs in this process, such as functiontool.New makes. t gets the
// agent.Context of the call of the tool that runs the program, and so the
// session, its state and the artifacts.
//
// A long-running tool is an error, as a program cannot wait for its end, and
// so is a tool that streams. A tool that asks for a confirmation fails when the
// program calls it: give it to the agent. A tool that acts on the agent through
// Actions, such as by a transfer, does so once the program has ended.
func Tool(t tool.Tool) (orochi.Tool, error) {
	f, ok := t.(functionTool)
	if !ok {
		return orochi.Tool{}, fmt.Errorf("adk: tool %q is not a function tool, which a program could call", t.Name())
	}
	if t.IsLongRunning() {
		return orochi.Tool{}, fmt.Errorf("adk: tool %q is long-running, and a program cannot wait for its end; give it to the agent", t.Name())
	}
	params, err := parameters(f.Declaration())
	if err != nil {
		return orochi.Tool{}, fmt.Errorf("adk: tool %q: its parameters: %w", t.Name(), err)
	}
	return codemode.Tool(t.Name(), t.Description(), params, func(ctx context.Context, args string) (string, error) {
		actx, ok := ctx.Value(agentKey{}).(agent.Context)
		if !ok {
			return "", errors.New("the tool runs only in a call of the agent")
		}
		var in map[string]any
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return "", err
		}
		out, err := f.Run(callContext{Context: actx, ctx: ctx}, in)
		if err != nil {
			return "", err
		}
		b, err := json.Marshal(out)
		return string(b), err
	})
}

// callContext is the agent.Context of the call of the tool that runs a
// program, as the tools that the program calls get it: it ends with the call
// of the tool, and it refuses to ask for a confirmation, which the program
// cannot wait for.
type callContext struct {
	agent.Context
	ctx context.Context
}

func (c callContext) Deadline() (time.Time, bool) { return c.ctx.Deadline() }
func (c callContext) Done() <-chan struct{}       { return c.ctx.Done() }
func (c callContext) Err() error                  { return c.ctx.Err() }
func (c callContext) Value(key any) any           { return c.ctx.Value(key) }

// ToolConfirmation is nil: a confirmation of the call of the program is none
// of the tools that the program calls.
func (callContext) ToolConfirmation() *toolconfirmation.ToolConfirmation { return nil }

// RequestConfirmation fails, before the tool changes the Actions of the call.
func (callContext) RequestConfirmation(string, any) error {
	return errors.New("the tool asks for a confirmation, which a program cannot wait for; give the tool to the agent")
}

// parameters returns the JSON Schema of the arguments of decl.
func parameters(decl *genai.FunctionDeclaration) (json.RawMessage, error) {
	switch {
	case decl == nil:
		return nil, nil
	case decl.ParametersJsonSchema != nil:
		return json.Marshal(decl.ParametersJsonSchema)
	case decl.Parameters != nil:
		b, err := json.Marshal(decl.Parameters)
		if err != nil {
			return nil, err
		}
		var v any
		if err := json.Unmarshal(b, &v); err != nil {
			return nil, err
		}
		lowerTypes(v)
		return json.Marshal(v)
	}
	return nil, nil
}

// lowerTypes writes the types of a genai.Schema, such as "OBJECT", as JSON
// Schema does, such as "object".
func lowerTypes(v any) {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			if s, ok := x.(string); ok && k == "type" {
				v[k] = strings.ToLower(s)
			} else {
				lowerTypes(x)
			}
		}
	case []any:
		for _, x := range v {
			lowerTypes(x)
		}
	}
}
