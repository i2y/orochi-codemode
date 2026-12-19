// Package adk gives the agents of ADK Go, Google's Agent Development Kit (v2),
// Code Mode with orochi: a tool that runs a Python program, in which the model
// calls Go functions, or the other tools of the agent, as Python functions.
//
// NewTool makes the tool from an orochi.Executor, whose ExecOptions.Tools are
// the functions. CodeMode makes it from function tools of ADK, such as those
// that functiontool.New makes.
package adk

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/i2y/orochi"
	"google.golang.org/adk/v2/agent"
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

// CodeMode returns the tool whose programs call tools as Python functions, and
// the Session in which the programs run; Close it when the conversation ends.
// The programs of all the calls of the tool share the Session, so give each
// conversation a tool of its own. Give the agent the tool in place of tools,
// and keep with the agent those that Tool refuses.
func CodeMode(tools []tool.Tool, cfg codemode.Config) (tool.Tool, *codemode.Session, error) {
	opts := cfg.ExecOptions
	opts.Tools = slices.Clone(opts.Tools)
	for _, t := range tools {
		ot, err := Tool(t)
		if err != nil {
			return nil, nil, err
		}
		opts.Tools = append(opts.Tools, ot)
	}
	s, err := codemode.NewSession(opts)
	if err != nil {
		return nil, nil, err
	}
	ct, err := newTool(cfg.Options, s.Describe(), s.Run)
	if err != nil {
		s.Close()
		return nil, nil, err
	}
	return ct, s, nil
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
