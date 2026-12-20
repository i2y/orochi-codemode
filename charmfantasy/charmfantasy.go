// Package charmfantasy gives the agents of Charm's Fantasy (charm.land/fantasy)
// Code Mode with orochi: a tool that runs a Python program, in which the model
// calls Go functions, or the other tools of the agent, as Python functions.
//
//	agent, err := charmfantasy.CodeMode(model, tools, codemode.Config{
//		ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS},
//	}, fantasy.WithSystemPrompt(prompt))
//	result, err := agent.Generate(ctx, fantasy.AgentCall{Prompt: question})
//
// CodeMode makes the agent, whose model has the tool, with tools of Fantasy
// as the functions. Each run of the agent has a Session of its own. NewTool
// makes the tool from an orochi.Executor instead, whose ExecOptions.Tools are
// the functions.
//
// The package is not named fantasy, so that a program imports it beside
// charm.land/fantasy without renaming either.
//
// Its guide is at https://i2y.github.io/orochi-codemode/frameworks/fantasy/.
package charmfantasy

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"charm.land/fantasy"
	"github.com/i2y/orochi"

	codemode "github.com/i2y/orochi-codemode"
)

// NewTool returns the tool that runs Python programs in e and answers with
// their Results in JSON. The names that a program defines stay for the next.
// Tell the model of the functions of e's ExecOptions.Tools in
// opts.Description, such as with codemode.Describe; without one, the tool
// describes a program with no functions.
func NewTool(e *orochi.Executor, opts codemode.Options) fantasy.AgentTool {
	return newTool(opts, codemode.Describe("", nil), func(ctx context.Context, code string) (string, error) {
		return codemode.Run(ctx, e, code)
	})
}

func newTool(opts codemode.Options, description string, run func(context.Context, string) (string, error)) *codeTool {
	return &codeTool{
		name:        cmp.Or(opts.Name, codemode.Name),
		description: cmp.Or(opts.Description, description),
		run:         run,
	}
}

// codeTool is the tool that runs Python programs. It is not Parallel: the
// programs of an Executor run one at a time.
type codeTool struct {
	name, description string
	run               func(context.Context, string) (string, error)
	providerOptions   fantasy.ProviderOptions
}

func (t *codeTool) Info() fantasy.ToolInfo {
	return fantasy.ToolInfo{
		Name:        t.name,
		Description: t.description,
		Parameters: map[string]any{
			"code": map[string]any{"type": "string", "description": codemode.CodeDescription},
		},
		Required: []string{"code"},
	}
}

func (t *codeTool) ProviderOptions() fantasy.ProviderOptions { return t.providerOptions }

func (t *codeTool) SetProviderOptions(opts fantasy.ProviderOptions) { t.providerOptions = opts }

// Run runs the program of call. Input without a string "code" is an error
// result, which the model can correct, and so is a program that does not
// finish, whose Result says how it ended. When a tool of the program ends the
// turn, the response ends it too. The error is only for an error of the run
// itself, such as an ended context or a closed Executor.
func (t *codeTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	var in struct {
		Code *string `json:"code"`
	}
	if json.Unmarshal([]byte(call.Input), &in) != nil || in.Code == nil {
		return fantasy.NewTextErrorResponse(`the input has no string "code"`), nil
	}
	p := &program{id: call.ID}
	text, err := t.run(context.WithValue(ctx, programKey{}, p), *in.Code)
	if err != nil {
		return fantasy.ToolResponse{}, err
	}
	resp := fantasy.NewTextResponse(text)
	resp.IsError = !finished(text)
	resp.StopTurn = p.turnEnded()
	return resp, nil
}

// finished reports whether text is the Result of a program that ran to its
// end.
func finished(text string) bool {
	var res orochi.Result
	return json.Unmarshal([]byte(text), &res) == nil && res.Stop == orochi.StopFinished
}

// program is a run of a program by the code tool: the ID of the call of the
// tool, which the IDs of the calls of the program extend, and whether one of
// these calls ended the turn.
type program struct {
	id string

	mu    sync.Mutex
	calls int
	ended bool
}

type programKey struct{}

// calls numbers the calls of tools by programs that no code tool runs.
var calls atomic.Int64

// nextCall returns the program of ctx, if a code tool runs it, and the ID of
// its next call of a tool. Once a call has ended the turn, the program can
// call no more tools.
func nextCall(ctx context.Context) (*program, string, error) {
	p, _ := ctx.Value(programKey{}).(*program)
	if p == nil {
		return nil, fmt.Sprintf("orochi/%d", calls.Add(1)), nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ended {
		return nil, "", errors.New("a tool ended the turn of the agent, so the program can call no more tools")
	}
	p.calls++
	return p, fmt.Sprintf("%s/%d", p.id, p.calls), nil
}

func (p *program) endTurn() {
	p.mu.Lock()
	p.ended = true
	p.mu.Unlock()
}

func (p *program) turnEnded() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ended
}

// testHookSession, when set, sees the Session of each run.
var testHookSession func(*codemode.Session)

// CodeMode returns an agent of model that has, beside the tools in opts, the
// tool whose programs call tools as Python functions. Each Generate and
// Stream of the agent has a Session of its own, which closes when it returns,
// so the names that a program defines stay for the next programs of the run,
// and no other run sees them.
//
// Give the agent the tools that return images or other media in opts, with
// fantasy.WithTools: a program gets only text. A call that names its
// ActiveTools must name the tool too, and a PrepareStep that sets the Tools of
// a step leaves the tool out of that step.
func CodeMode(model fantasy.LanguageModel, tools []fantasy.AgentTool, cfg codemode.Config, opts ...fantasy.AgentOption) (fantasy.Agent, error) {
	if model == nil {
		return nil, errors.New("charmfantasy: no model")
	}
	exec := cfg.ExecOptions
	exec.Tools = slices.Clone(exec.Tools)
	for _, t := range tools {
		ot, err := Tool(t)
		if err != nil {
			return nil, err
		}
		exec.Tools = append(exec.Tools, ot)
	}
	// A Session that runs nothing checks the tools and gives the description,
	// without an interpreter.
	s, err := codemode.NewSession(exec)
	if err != nil {
		return nil, err
	}
	description := s.Describe()
	s.Close()
	return &agent{model: model, opts: slices.Clone(opts), exec: exec, options: cfg.Options, description: description}, nil
}

// agent makes, for each run, an agent of Fantasy with the code tool of a
// Session of the run.
type agent struct {
	model       fantasy.LanguageModel
	opts        []fantasy.AgentOption
	exec        orochi.ExecOptions
	options     codemode.Options
	description string
}

var _ fantasy.Agent = (*agent)(nil)

func (a *agent) Generate(ctx context.Context, call fantasy.AgentCall) (*fantasy.AgentResult, error) {
	run, s, err := a.run()
	if err != nil {
		return nil, err
	}
	defer s.Close()
	return run.Generate(ctx, call)
}

func (a *agent) Stream(ctx context.Context, call fantasy.AgentStreamCall) (*fantasy.AgentResult, error) {
	run, s, err := a.run()
	if err != nil {
		return nil, err
	}
	defer s.Close()
	return run.Stream(ctx, call)
}

// run returns the agent of one run and the Session of its programs.
func (a *agent) run() (fantasy.Agent, *codemode.Session, error) {
	s, err := codemode.NewSession(a.exec)
	if err != nil {
		return nil, nil, err
	}
	if testHookSession != nil {
		testHookSession(s)
	}
	ct := newTool(a.options, a.description, s.Run)
	return fantasy.NewAgent(a.model, append(slices.Clone(a.opts), fantasy.WithTools(ct))...), s, nil
}

// Tool returns the orochi.Tool by which a program calls t, with the ToolCall
// that the agent would make: its ID is that of the call of the code tool, a
// slash and a number. A tool that is not Parallel runs alone, as its calls
// are Mutating with no Keys.
//
// A response that IsError is the error of the call, and so is an image or
// other media: give such tools to the agent. When a response ends the turn,
// the program gets its text, its later calls of tools fail, and the turn of
// the agent ends with the program.
func Tool(t fantasy.AgentTool) (orochi.Tool, error) {
	if t == nil {
		return orochi.Tool{}, errors.New("charmfantasy: a nil tool")
	}
	info := t.Info()
	params, err := json.Marshal(map[string]any{"type": "object", "properties": info.Parameters, "required": info.Required})
	if err != nil {
		return orochi.Tool{}, fmt.Errorf("charmfantasy: tool %q: its parameters: %w", info.Name, err)
	}
	ot, err := codemode.Tool(info.Name, info.Description, params, func(ctx context.Context, args string) (string, error) {
		// The agent checks the required parameters before it calls a tool.
		var in map[string]any
		if err := json.Unmarshal([]byte(args), &in); err != nil {
			return "", err
		}
		for _, name := range info.Required {
			if _, ok := in[name]; !ok {
				return "", fmt.Errorf("missing required parameter: %s", name)
			}
		}
		p, id, err := nextCall(ctx)
		if err != nil {
			return "", err
		}
		resp, err := t.Run(ctx, fantasy.ToolCall{ID: id, Name: info.Name, Input: args})
		if err != nil {
			return "", err
		}
		if resp.StopTurn && p != nil {
			p.endTurn()
		}
		switch {
		case resp.IsError:
			return "", errors.New(resp.Content)
		case resp.Type == "image" || resp.Type == "media" || len(resp.Data) > 0:
			return "", fmt.Errorf("the tool returned %s, which a program cannot take; give the tool to the agent", cmp.Or(resp.MediaType, resp.Type))
		}
		return resp.Content, nil
	})
	if err != nil {
		return orochi.Tool{}, err
	}
	ot.Mutating = !info.Parallel
	return ot, nil
}
