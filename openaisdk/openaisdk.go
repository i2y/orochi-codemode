// Package openaisdk gives agents built on the OpenAI Go SDK Code Mode with
// orochi: a function tool that runs a Python program, in which the model calls
// Go functions as Python functions.
//
// NewTool makes the tool from an orochi.Executor, whose ExecOptions.Tools are
// the functions. The package has no CodeMode: the SDK has no tool type that
// holds a Go function, so there are no tools of the agent for the programs to
// call.
//
// Its guide is at https://i2y.github.io/orochi-codemode/frameworks/openai/.
package openaisdk

import (
	"cmp"
	"context"
	"encoding/json"

	"github.com/i2y/orochi"
	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/responses"

	codemode "github.com/i2y/orochi-codemode"
)

// CodeTool is the function tool that runs Python programs. Use Param and Run
// with the Responses API.
type CodeTool struct {
	name        string
	description string
	run         func(context.Context, string) (string, error)
}

// NewTool returns the tool that runs Python programs in e and answers with
// their Results in JSON. The names that a program defines stay for the next.
// Tell the model of the functions of e's ExecOptions.Tools in
// opts.Description, such as with codemode.Describe; without one, the tool
// describes a program with no functions.
func NewTool(e *orochi.Executor, opts codemode.Options) *CodeTool {
	return &CodeTool{
		name:        cmp.Or(opts.Name, codemode.Name),
		description: cmp.Or(opts.Description, codemode.Describe("", nil)),
		run: func(ctx context.Context, code string) (string, error) {
			return codemode.Run(ctx, e, code)
		},
	}
}

// Param returns the function tool for Responses.New.
func (t *CodeTool) Param() responses.ToolUnionParam {
	return responses.ToolUnionParam{OfFunction: &responses.FunctionToolParam{
		Name:        t.name,
		Description: openai.String(t.description),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"code": map[string]any{"type": "string", "description": codemode.CodeDescription},
			},
			"required": []string{"code"},
		},
	}}
}

// Run runs one function call and returns its function_call_output item. A
// call of another tool, or arguments without a string "code", gives an output
// that says so and a nil error. The error is only for an error of the run
// itself, such as an ended context or a closed Executor.
func (t *CodeTool) Run(ctx context.Context, call responses.ResponseFunctionToolCall) (responses.ResponseInputItemUnionParam, error) {
	if call.Name != t.name {
		return output(call.CallID, "unknown function"), nil
	}
	code, ok := codeString([]byte(call.Arguments))
	if !ok {
		return output(call.CallID, `arguments have no string "code"`), nil
	}
	text, err := t.run(ctx, code)
	if err != nil {
		return responses.ResponseInputItemUnionParam{}, err
	}
	return output(call.CallID, text), nil
}

func output(callID, text string) responses.ResponseInputItemUnionParam {
	return responses.ResponseInputItemUnionParam{OfFunctionCallOutput: &responses.ResponseInputItemFunctionCallOutputParam{
		CallID: openai.String(callID),
		Output: responses.ResponseInputItemFunctionCallOutputOutputUnionParam{OfString: openai.String(text)},
	}}
}

// codeString returns the program in the arguments, or false when they are not
// a JSON object with a string "code".
func codeString(input []byte) (string, bool) {
	var in struct {
		Code *string `json:"code"`
	}
	if json.Unmarshal(input, &in) != nil || in.Code == nil {
		return "", false
	}
	return *in.Code, true
}
