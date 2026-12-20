// Package codemode gives an agent Code Mode with orochi, a Python 3.14
// interpreter in pure Go. Instead of calling its tools one at a time, the
// model writes a Python program that calls them as functions. orochi runs the
// program in this process, under its sandbox, and only what the program
// returns goes back to the model.
//
// This package has what the frameworks share. The package of each framework,
// beside this one, makes a tool of the framework in two ways:
//
//   - NewTool makes it from an orochi.Executor. The program calls the Go
//     functions of the Executor's ExecOptions.Tools.
//   - CodeMode makes it from the tools of the framework that the agent already
//     has, which the program then calls in place of the model.
//
// The documentation, with a page for each framework, is at
// https://i2y.github.io/orochi-codemode/.
package codemode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/i2y/orochi"
)

// Name is the name of the tool, as in orochi's guide to agent frameworks.
const Name = "run_python"

// DefaultMaxOutput is the Limits.MaxOutput of a Session whose ExecOptions have
// none. It is smaller than that of orochi, as the output goes into the context
// of the model.
const DefaultMaxOutput = 32 << 10

// CodeDescription describes the one argument of the tool, "code".
const CodeDescription = "The Python program to run."

// InputSchema is the JSON Schema of the arguments of the tool.
const InputSchema = `{"type":"object","properties":{"code":{"type":"string","description":"The Python program to run."}},"required":["code"]}`

// Input is the arguments of the tool.
type Input struct {
	Code string `json:"code"`
}

// Code returns the program in args, the arguments of the tool in JSON.
func Code(args string) (string, error) {
	var in Input
	if err := json.Unmarshal([]byte(args), &in); err != nil {
		return "", fmt.Errorf(`codemode: the arguments are not {"code": "..."}: %w`, err)
	}
	return in.Code, nil
}

// Options name and describe the tool.
type Options struct {
	// Name is the name of the tool. Empty is Name.
	Name string
	// Description tells the model what the tool does. When it is empty,
	// NewTool takes Describe("", nil), and CodeMode describes the tools that it
	// gives the programs.
	Description string
}

// Config configures CodeMode: the tool whose programs call the tools of the
// agent, and the Session in which they run.
type Config struct {
	Options
	// ExecOptions are those of the Session: its sandbox, limits, standard
	// library and backend. The tools of the agent come after its Tools.
	ExecOptions orochi.ExecOptions
}

const description = `Runs a Python 3.14 program, and returns what it prints and the value of its last expression. Only that comes back to you, so do the loops, filters, joins and sums in the program, and return the answer instead of the raw data.

- Names stay from one call of this tool to the next.
- The standard library is there. NumPy and pandas are not.
`

const toolsDescription = `- The program can call the functions below: start with "import %[1]s" and call %[1]s.NAME(...). A result in JSON arrives as Python dicts and lists. A failed call raises %[1]s.ToolError.

Functions:
`

// Describe returns the description of the tool for the model: what a program
// can do, and the functions that it can import from module ("tools" when
// empty), which are tools. A tool whose Description does not start with its
// signature gets one made of its Params.
func Describe(module string, tools []orochi.Tool) string {
	if len(tools) == 0 {
		return description
	}
	if module == "" {
		module = "tools"
	}
	var b strings.Builder
	b.WriteString(description)
	fmt.Fprintf(&b, toolsDescription, module)
	for _, t := range tools {
		doc := strings.TrimSpace(t.Description)
		if !strings.HasPrefix(doc, t.Name+"(") {
			sig := t.Name + "(" + strings.Join(t.Params, ", ") + ")"
			if doc == "" {
				doc = sig
			} else {
				doc = sig + "\n    " + strings.ReplaceAll(doc, "\n", "\n    ")
			}
		}
		b.WriteString("\n" + doc + "\n")
	}
	return b.String()
}

// Run runs code in e and returns its Result in JSON, the answer of the tool to
// the model. What goes wrong in the program, a limit included, is in the
// Result; the error is for a ctx that ended and for an Executor that cannot
// run code, such as a closed one.
func Run(ctx context.Context, e *orochi.Executor, code string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	res, err := e.Execute(ctx, code)
	if err != nil {
		return "", err
	}
	if ctx.Err() != nil && (res.Stop == orochi.StopCancelled || res.Stop == orochi.StopTime) {
		return "", context.Cause(ctx)
	}
	return jsonText(res)
}

// jsonText writes v in JSON. An escaped <, > or & would only take tokens.
func jsonText(v any) (string, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

// A Session runs the programs of one conversation in an Executor, so that the
// names that a program defines stay for the next. The Executor starts at the
// first program, and a Session that runs none costs little. The methods may be
// called from any goroutine, and the programs run one at a time.
type Session struct {
	opts orochi.ExecOptions

	mu     sync.Mutex
	e      *orochi.Executor
	closed bool
}

// NewSession returns a Session whose Executor has opts, with DefaultMaxOutput
// for a MaxOutput of 0. Its programs have the standard library when
// opts.Stdlib has it, such as stdlib.FS.
func NewSession(opts orochi.ExecOptions) (*Session, error) {
	if err := check(opts.Tools); err != nil {
		return nil, err
	}
	opts.Tools = slices.Clone(opts.Tools)
	if opts.Limits.MaxOutput == 0 {
		opts.Limits.MaxOutput = DefaultMaxOutput
	}
	return &Session{opts: opts}, nil
}

// check reports a tool that a program could not call.
func check(tools []orochi.Tool) error {
	seen := map[string]bool{}
	for _, t := range tools {
		switch {
		case t.Name == "":
			return errors.New("codemode: a tool has no Name")
		case t.Call == nil:
			return fmt.Errorf("codemode: tool %q has no Call", t.Name)
		case seen[t.Name]:
			return fmt.Errorf("codemode: two tools are %s in Python", t.Name)
		}
		seen[t.Name] = true
	}
	return nil
}

// Describe returns the description of the tool whose programs s runs.
func (s *Session) Describe() string { return Describe(s.opts.ToolModule, s.opts.Tools) }

func (s *Session) executor() (*orochi.Executor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("codemode: the Session is closed")
	}
	if s.e == nil {
		e, err := orochi.NewExecutor(s.opts)
		if err != nil {
			return nil, fmt.Errorf("codemode: %w", err)
		}
		s.e = e
	}
	return s.e, nil
}

// Run runs code in the Executor of the session, as Run does.
func (s *Session) Run(ctx context.Context, code string) (string, error) {
	e, err := s.executor()
	if err != nil {
		return "", err
	}
	return Run(ctx, e, code)
}

// Close ends the session, and the program that it runs.
func (s *Session) Close() error {
	s.mu.Lock()
	e := s.e
	s.e, s.closed = nil, true
	s.mu.Unlock()
	if e == nil {
		return nil
	}
	return e.Close()
}
