// Package agentframework gives the agents of the Microsoft Agent Framework for
// Go Code Mode with orochi: a tool that runs a Python program, in which the
// model calls Go functions, or the other tools of the agent, as Python
// functions.
//
// NewTool makes the tool from an orochi.Executor, whose ExecOptions.Tools are
// the functions. CodeMode makes it from tools of the framework.
package agentframework

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/i2y/orochi"
	"github.com/microsoft/agent-framework-go/tool"
	"github.com/microsoft/agent-framework-go/tool/functool"

	codemode "github.com/i2y/orochi-codemode"
)

// input is the arguments of the tool.
type input struct {
	Code string `json:"code" jsonschema:"The Python program to run."`
}

// NewTool returns the tool that runs Python programs in e and answers with
// their Results in JSON. The names that a program defines stay for the next.
// Tell the model of the functions of e's ExecOptions.Tools in
// opts.Description, such as with codemode.Describe; without one, the tool
// describes a program with no functions.
func NewTool(e *orochi.Executor, opts codemode.Options) (tool.FuncTool, error) {
	return newTool(opts, codemode.Describe("", nil), func(ctx context.Context, code string) (string, error) {
		return codemode.Run(ctx, e, code)
	})
}

func newTool(opts codemode.Options, description string, run func(context.Context, string) (string, error)) (tool.FuncTool, error) {
	return functool.New(functool.Config{
		Name:        cmp.Or(opts.Name, codemode.Name),
		Description: cmp.Or(opts.Description, description),
	}, func(ctx context.Context, in input) (string, error) {
		return run(ctx, in.Code)
	})
}

// CodeMode returns the tool whose programs call tools as Python functions,
// and the Session in which the programs run; Close it when the conversation
// ends. The programs of all the calls of the tool share the Session, so give
// each conversation a tool of its own. Give the agent the tool in place of
// tools, and keep with the agent those that must ask a person, which Tool
// refuses.
func CodeMode(tools []tool.Tool, cfg codemode.Config) (tool.FuncTool, *codemode.Session, error) {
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
	ft, err := newTool(cfg.Options, s.Describe(), s.Run)
	if err != nil {
		s.Close()
		return nil, nil, err
	}
	return ft, s, nil
}

// Tool returns the orochi.Tool by which a program calls t. t must be a
// tool.FuncTool, which runs in this process. A tool that requires approval is
// an error: a program cannot stop to ask for it.
func Tool(t tool.Tool) (orochi.Tool, error) {
	if a, ok := t.(tool.ApprovalRequiredTool); ok && a.ApprovalRequired() {
		return orochi.Tool{}, fmt.Errorf("agentframework: tool %q requires approval, which a program cannot ask for; give it to the agent", t.Name())
	}
	f, ok := t.(tool.FuncTool)
	if !ok {
		return orochi.Tool{}, fmt.Errorf("agentframework: tool %q is not a tool.FuncTool, which a program could call", t.Name())
	}
	params, err := json.Marshal(f.Schema())
	if err != nil {
		return orochi.Tool{}, fmt.Errorf("agentframework: tool %q: its schema: %w", t.Name(), err)
	}
	return codemode.Tool(t.Name(), t.Description(), params, func(ctx context.Context, args string) (string, error) {
		out, err := f.Call(ctx, args)
		if err != nil {
			return "", err
		}
		return text(out)
	})
}

// text is a result of a tool as a program gets it: a string as it is, and
// anything else in JSON.
func text(v any) (string, error) {
	switch v := v.(type) {
	case string:
		return v, nil
	case json.RawMessage:
		return string(v), nil
	case []byte:
		return string(v), nil
	}
	b, err := json.Marshal(v)
	return string(b), err
}
