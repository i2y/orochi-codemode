// Package anthropicsdk gives agents built on the Anthropic Go SDK Code Mode
// with orochi: a tool that runs a Python program, in which the model calls Go
// functions, or the other tools of the agent, as Python functions.
//
// NewTool makes the tool from an orochi.Executor, whose ExecOptions.Tools are
// the functions. CodeMode makes it from tools of the SDK's BetaToolRunner.
//
// Its guide is at https://i2y.github.io/orochi-codemode/frameworks/anthropic/.
package anthropicsdk

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	anthropic "github.com/anthropics/anthropic-sdk-go"
	"github.com/i2y/orochi"

	codemode "github.com/i2y/orochi-codemode"
)

// CodeTool is the tool that runs Python programs. Use Param and Run with the
// Messages API, or use it as an anthropic.BetaTool of the SDK's
// BetaToolRunner.
type CodeTool struct {
	name        string
	description string
	run         func(context.Context, string) (string, error)
}

var _ anthropic.BetaTool = (*CodeTool)(nil)

// NewTool returns the tool that runs Python programs in e and answers with
// their Results in JSON. The names that a program defines stay for the next.
// Tell the model of the functions of e's ExecOptions.Tools in
// opts.Description, such as with codemode.Describe; without one, the tool
// describes a program with no functions.
func NewTool(e *orochi.Executor, opts codemode.Options) *CodeTool {
	return newTool(opts, codemode.Describe("", nil), func(ctx context.Context, code string) (string, error) {
		return codemode.Run(ctx, e, code)
	})
}

func newTool(opts codemode.Options, description string, run func(context.Context, string) (string, error)) *CodeTool {
	return &CodeTool{
		name:        cmp.Or(opts.Name, codemode.Name),
		description: cmp.Or(opts.Description, description),
		run:         run,
	}
}

// CodeMode returns the tool whose programs call tools as Python functions,
// and the Session in which the programs run; Close it when the conversation
// ends. The programs of all the calls of the tool share the Session, so give
// each conversation a tool of its own. Give the agent the tool in place of
// tools.
func CodeMode(tools []anthropic.BetaTool, cfg codemode.Config) (*CodeTool, *codemode.Session, error) {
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

// Name returns the name of the tool.
func (t *CodeTool) Name() string { return t.name }

// Description returns the description of the tool.
func (t *CodeTool) Description() string { return t.description }

// InputSchema returns the JSON Schema of the arguments of the tool.
func (t *CodeTool) InputSchema() anthropic.BetaToolInputSchemaParam {
	return anthropic.BetaToolInputSchemaParam{
		Properties: schemaProperties(),
		Required:   []string{"code"},
	}
}

func schemaProperties() map[string]any {
	return map[string]any{
		"code": map[string]any{"type": "string", "description": codemode.CodeDescription},
	}
}

// Param returns the tool for Messages.New.
func (t *CodeTool) Param() anthropic.ToolUnionParam {
	return anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{
		Name:        t.name,
		Description: anthropic.String(t.description),
		InputSchema: anthropic.ToolInputSchemaParam{
			Properties: schemaProperties(),
			Required:   []string{"code"},
		},
	}}
}

// Run runs one tool_use block and returns its tool_result block. A block for
// another tool, or input without a string "code", gives an error result and a
// nil error. The error is only for an error of the run itself, such as an
// ended context or a closed Executor.
func (t *CodeTool) Run(ctx context.Context, use anthropic.ToolUseBlock) (anthropic.ContentBlockParamUnion, error) {
	if use.Name != t.name {
		return anthropic.NewToolResultBlock(use.ID, "unknown tool", true), nil
	}
	code, ok := codeString(use.Input)
	if !ok {
		return anthropic.NewToolResultBlock(use.ID, `input has no string "code"`, true), nil
	}
	text, err := t.run(ctx, code)
	if err != nil {
		return anthropic.ContentBlockParamUnion{}, err
	}
	return anthropic.NewToolResultBlock(use.ID, text, errored(text)), nil
}

// Execute runs the tool with its arguments in JSON, as the SDK's
// BetaToolRunner does. Arguments without a string "code" are an error, which
// the runner gives the model as an error result. A program that does not
// finish is not an error: its Result says how it ended.
func (t *CodeTool) Execute(ctx context.Context, input json.RawMessage) ([]anthropic.BetaToolResultBlockParamContentUnion, error) {
	code, ok := codeString(input)
	if !ok {
		return nil, fmt.Errorf("anthropicsdk: input has no string \"code\"")
	}
	text, err := t.run(ctx, code)
	if err != nil {
		return nil, err
	}
	return []anthropic.BetaToolResultBlockParamContentUnion{
		{OfText: &anthropic.BetaTextBlockParam{Text: text}},
	}, nil
}

// codeString returns the program in input, or false when input is not a JSON
// object with a string "code".
func codeString(input []byte) (string, bool) {
	var in struct {
		Code *string `json:"code"`
	}
	if json.Unmarshal(input, &in) != nil || in.Code == nil {
		return "", false
	}
	return *in.Code, true
}

// errored reports whether the Result in text did not finish.
func errored(text string) bool {
	var res struct {
		Stop string `json:"stop"`
	}
	return json.Unmarshal([]byte(text), &res) != nil || res.Stop != "finished"
}

// Tool returns the orochi.Tool by which a program calls t. A result is the
// text of its text blocks joined by a newline, or, when a block is not text,
// the JSON of all the blocks.
func Tool(t anthropic.BetaTool) (orochi.Tool, error) {
	if t == nil {
		return orochi.Tool{}, fmt.Errorf("anthropicsdk: a nil tool")
	}
	params, err := json.Marshal(t.InputSchema())
	if err != nil {
		return orochi.Tool{}, fmt.Errorf("anthropicsdk: tool %q: its schema: %w", t.Name(), err)
	}
	return codemode.Tool(t.Name(), t.Description(), params, func(ctx context.Context, args string) (string, error) {
		blocks, err := t.Execute(ctx, json.RawMessage(args))
		if err != nil {
			return "", err
		}
		return blocksText(blocks)
	})
}

// blocksText is a result of a tool as a program gets it.
func blocksText(blocks []anthropic.BetaToolResultBlockParamContentUnion) (string, error) {
	texts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if block.OfText == nil {
			b, err := json.Marshal(blocks)
			return string(b), err
		}
		texts = append(texts, block.OfText.Text)
	}
	return strings.Join(texts, "\n"), nil
}
