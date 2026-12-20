// Package langchaingo gives the agents of LangChainGo Code Mode with orochi:
// a tool that runs a Python program, in which the model calls Go functions, or
// the other tools of the agent, as Python functions.
//
// NewTool makes the tool from an orochi.Executor, whose ExecOptions.Tools are
// the functions. CodeMode makes it from tools of the framework.
//
// Its guide is at https://i2y.github.io/orochi-codemode/frameworks/langchaingo/.
package langchaingo

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/i2y/orochi"
	"github.com/tmc/langchaingo/tools"

	codemode "github.com/i2y/orochi-codemode"
)

// codeTool is the tool that runs Python programs.
type codeTool struct {
	name        string
	description string
	run         func(context.Context, string) (string, error)
}

var _ tools.Tool = codeTool{}

// NewTool returns the tool that runs Python programs in e and answers with
// their Results in JSON. The names that a program defines stay for the next.
// Tell the model of the functions of e's ExecOptions.Tools in
// opts.Description, such as with codemode.Describe; without one, the tool
// describes a program with no functions.
func NewTool(e *orochi.Executor, opts codemode.Options) tools.Tool {
	return newTool(opts, codemode.Describe("", nil), func(ctx context.Context, code string) (string, error) {
		return codemode.Run(ctx, e, code)
	})
}

func newTool(opts codemode.Options, description string, run func(context.Context, string) (string, error)) tools.Tool {
	return codeTool{
		name:        cmp.Or(opts.Name, codemode.Name),
		description: cmp.Or(opts.Description, description),
		run:         run,
	}
}

// Name returns the name of the tool.
func (t codeTool) Name() string { return t.name }

// Description returns the description of the tool.
func (t codeTool) Description() string { return t.description }

// Call runs input as the program. When input is a JSON object with a string
// "code", Call runs that string instead.
func (t codeTool) Call(ctx context.Context, input string) (string, error) {
	return t.run(ctx, program(input))
}

// program returns the program in input: the string "code" of a JSON object,
// or else input itself.
func program(input string) string {
	var in struct {
		Code *string `json:"code"`
	}
	if json.Unmarshal([]byte(input), &in) == nil && in.Code != nil {
		return *in.Code
	}
	return input
}

// CodeMode returns the tool whose programs call ts as Python functions, and
// the Session in which the programs run; Close it when the conversation ends.
// The programs of all the calls of the tool share the Session, so give each
// conversation a tool of its own. Give the agent the tool in place of ts.
func CodeMode(ts []tools.Tool, cfg codemode.Config) (tools.Tool, *codemode.Session, error) {
	opts := cfg.ExecOptions
	opts.Tools = slices.Clone(opts.Tools)
	for _, t := range ts {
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
	return newTool(cfg.Options, s.Describe(), s.Run), s, nil
}

// inputSchema is the schema of the one string argument of a tool of
// LangChainGo.
const inputSchema = `{"type":"object","properties":{"input":{"type":"string","description":"The input of the tool."}},"required":["input"]}`

// Tool returns the orochi.Tool by which a program calls t. Its Python
// function takes the tool's one string input as input.
func Tool(t tools.Tool) (orochi.Tool, error) {
	if t == nil {
		return orochi.Tool{}, fmt.Errorf("langchaingo: a nil tool")
	}
	return codemode.Tool(t.Name(), t.Description(), json.RawMessage(inputSchema), func(ctx context.Context, args string) (string, error) {
		var in struct {
			Input string `json:"input"`
		}
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return "", err
		}
		return t.Call(ctx, in.Input)
	})
}
