// Package genkitgo gives the agents of Genkit Go Code Mode with orochi: a
// tool that runs a Python program, in which the model calls Go functions, or
// the other tools of the agent, as Python functions.
//
// NewTool makes the tool from an orochi.Executor, whose ExecOptions.Tools are
// the functions. CodeMode makes it from tools of the framework.
//
// Its guide is at https://i2y.github.io/orochi-codemode/frameworks/genkit/.
package genkitgo

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/firebase/genkit/go/ai"
	"github.com/i2y/orochi"

	codemode "github.com/i2y/orochi-codemode"
)

// input is the arguments of the tool.
type input struct {
	Code string `json:"code" jsonschema_description:"The Python program to run."`
}

// NewTool returns the tool that runs Python programs in e and answers with
// their Results. The names that a program defines stay for the next. Tell the
// model of the functions of e's ExecOptions.Tools in opts.Description, such as
// with codemode.Describe; without one, the tool describes a program with no
// functions.
func NewTool(e *orochi.Executor, opts codemode.Options) ai.Tool {
	return newTool(opts, codemode.Describe("", nil), func(ctx context.Context, code string) (string, error) {
		return codemode.Run(ctx, e, code)
	})
}

func newTool(opts codemode.Options, description string, run func(context.Context, string) (string, error)) ai.Tool {
	return ai.NewTool(cmp.Or(opts.Name, codemode.Name), cmp.Or(opts.Description, description),
		func(ctx *ai.ToolContext, in input) (orochi.Result, error) {
			text, err := run(ctx, in.Code)
			if err != nil {
				return orochi.Result{}, err
			}
			var res orochi.Result
			if err := json.Unmarshal([]byte(text), &res); err != nil {
				return orochi.Result{}, fmt.Errorf("genkitgo: the Result is not JSON: %w", err)
			}
			return res, nil
		})
}

// CodeMode returns the tool whose programs call tools as Python functions,
// and the Session in which the programs run; Close it when the conversation
// ends. The programs of all the calls of the tool share the Session, so give
// each conversation a tool of its own. Give the agent the tool in place of
// tools.
func CodeMode(tools []ai.Tool, cfg codemode.Config) (ai.Tool, *codemode.Session, error) {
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
	return newTool(cfg.Options, s.Describe(), s.Run), s, nil
}

// Tool returns the orochi.Tool by which a program calls t. A multipart tool
// is an error, as a program would get its output without its parts. A tool
// that interrupts, to wait for an answer from outside, fails in the program,
// which cannot wait for one: give such a tool to the agent itself.
func Tool(t ai.Tool) (orochi.Tool, error) {
	if t == nil {
		return orochi.Tool{}, errors.New("genkitgo: a nil tool")
	}
	def := t.Definition()
	if def == nil {
		return orochi.Tool{}, fmt.Errorf("genkitgo: tool %q has no definition, which a program could not use", t.Name())
	}
	if def.Metadata["multipart"] == true {
		return orochi.Tool{}, fmt.Errorf("genkitgo: tool %q is multipart, and a program would get its output without its parts; give it to the agent", t.Name())
	}
	params, err := json.Marshal(def.InputSchema)
	if err != nil {
		return orochi.Tool{}, fmt.Errorf("genkitgo: tool %q: its schema: %w", t.Name(), err)
	}
	prefix := "error calling tool " + t.Name() + ": "
	return codemode.Tool(t.Name(), def.Description, params, func(ctx context.Context, args string) (string, error) {
		var in any
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return "", err
		}
		out, err := t.RunRaw(ctx, in)
		if interrupted, _ := ai.IsToolInterruptError(err); interrupted {
			return "", errors.New("the tool interrupts to wait for an answer, which a program cannot wait for; give the tool to the agent")
		}
		if err != nil {
			// RunRaw puts the name of the tool before the error, and the
			// program knows which tool it called.
			if inner := errors.Unwrap(err); inner != nil && err.Error() == prefix+inner.Error() {
				return "", inner
			}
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
