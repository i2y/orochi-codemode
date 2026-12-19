package agentframework_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/i2y/orochi"
	"github.com/i2y/orochi/stdlib"
	"github.com/microsoft/agent-framework-go/agent"
	"github.com/microsoft/agent-framework-go/agent/harness/toolautocall"
	"github.com/microsoft/agent-framework-go/message"
	"github.com/microsoft/agent-framework-go/tool"
	"github.com/microsoft/agent-framework-go/tool/functool"

	codemode "github.com/i2y/orochi-codemode"
	"github.com/i2y/orochi-codemode/agentframework"
)

// result is the part of orochi's Result that the tests read.
type result struct {
	Value     string `json:"value"`
	ToolCalls int    `json:"tool_calls"`
	Exception *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"exception"`
}

// call calls ft as the agent does when the model asks for it.
func call(t *testing.T, ft tool.FuncTool, code string) result {
	t.Helper()
	args, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		t.Fatal(err)
	}
	out, err := ft.Call(t.Context(), string(args))
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	text, ok := out.(string)
	if !ok {
		t.Fatalf("Call returned a %T, want a string", out)
	}
	var r result
	if err := json.Unmarshal([]byte(text), &r); err != nil {
		t.Fatalf("not a Result in JSON: %v\n%s", err, text)
	}
	return r
}

func TestNewTool(t *testing.T) {
	lookup := orochi.Tool{
		Name:        "lookup_order",
		Description: "lookup_order(order_id) returns a dict with id and total.",
		Params:      []string{"order_id"},
		Call: func(_ context.Context, args string) (string, error) {
			var in struct {
				OrderID int `json:"order_id"`
			}
			if err := json.Unmarshal([]byte(args), &in); err != nil {
				return "", err
			}
			return fmt.Sprintf(`{"id": %d, "total": %d}`, in.OrderID, in.OrderID/10), nil
		},
	}
	opts := orochi.ExecOptions{Stdlib: stdlib.FS, Tools: []orochi.Tool{lookup}}
	e, err := orochi.NewExecutor(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ft, err := agentframework.NewTool(e, codemode.Options{Description: codemode.Describe("", opts.Tools)})
	if err != nil {
		t.Fatal(err)
	}
	if ft.Name() != codemode.Name || !strings.Contains(ft.Description(), "\nlookup_order(order_id) returns") {
		t.Errorf("Name = %q, Description =\n%s", ft.Name(), ft.Description())
	}
	schema, err := json.Marshal(ft.Schema())
	if err != nil || !strings.Contains(string(schema), `"code"`) || !strings.Contains(string(schema), `"required":["code"]`) {
		t.Errorf("Schema = %s, %v", schema, err)
	}
	if r := call(t, ft, "from tools import lookup_order\nsum(lookup_order(i)['total'] for i in (1000, 2000))"); r.Value != "300" || r.ToolCalls != 2 {
		t.Errorf("a program that calls the Go function: %+v", r)
	}

	plain, err := agentframework.NewTool(e, codemode.Options{Name: "python"})
	if err != nil {
		t.Fatal(err)
	}
	if plain.Name() != "python" || plain.Description() != codemode.Describe("", nil) {
		t.Errorf("the defaults: Name = %q, Description =\n%s", plain.Name(), plain.Description())
	}
}

type orderID struct {
	ID int `json:"id" jsonschema:"The number of the order."`
}

type order struct {
	ID     int    `json:"id"`
	Total  int    `json:"total"`
	Status string `json:"status"`
}

// separator parts the programs of a question.
const separator = "\n===\n"

// scripted is a provider that runs the programs of the question with the tool
// run_python, one at a time, and then answers with their results, a line for
// each. It keeps the tools that the agent gave it.
type scripted struct {
	mu    sync.Mutex
	tools map[string]string
}

func (p *scripted) run(_ context.Context, messages []*message.Message, options ...agent.Option) iter.Seq2[*agent.ResponseUpdate, error] {
	p.mu.Lock()
	if p.tools == nil {
		p.tools = map[string]string{}
	}
	for t := range agent.AllOptions(options, agent.WithTool) {
		p.tools[t.Name()] = t.Description()
	}
	p.mu.Unlock()
	var programs, results []string
	for _, m := range messages {
		for _, c := range m.Contents {
			switch c := c.(type) {
			case *message.TextContent:
				if m.Role == message.RoleUser {
					programs, results = strings.Split(c.Text, separator), nil
				}
			case *message.FunctionResultContent:
				results = append(results, fmt.Sprint(c.Result))
			}
		}
	}
	return func(yield func(*agent.ResponseUpdate, error) bool) {
		if len(results) == len(programs) {
			yield(&agent.ResponseUpdate{Role: message.RoleAssistant, Contents: []message.Content{
				&message.TextContent{Text: strings.Join(results, "\n")},
			}}, nil)
			return
		}
		args, _ := json.Marshal(map[string]string{"code": programs[len(results)]})
		yield(&agent.ResponseUpdate{Role: message.RoleAssistant, Contents: []message.Content{
			&message.FunctionCallContent{CallID: fmt.Sprintf("call%d", len(results)), Name: codemode.Name, Arguments: string(args)},
		}}, nil)
	}
}

func newAgent(run agent.RunFunc, middlewares ...agent.Middleware) *agent.Agent {
	return agent.New(agent.ProviderConfig{Run: run, RunLoop: toolautocall.New(toolautocall.Config{})},
		agent.Config{Middlewares: middlewares})
}

// ask runs the programs in a run of a, and returns the Results of the
// programs, from the answer.
func ask(t *testing.T, a *agent.Agent, programs string) []result {
	t.Helper()
	resp, err := a.RunText(t.Context(), programs).Collect()
	if err != nil {
		t.Fatalf("the run failed: %v", err)
	}
	answer := ""
	for c := range resp.Contents() {
		if text, ok := c.(*message.TextContent); ok {
			answer = text.Text
		}
	}
	var rs []result
	for line := range strings.SplitSeq(answer, "\n") {
		var r result
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("not a Result in JSON: %v\n%s", err, line)
		}
		rs = append(rs, r)
	}
	return rs
}

func values(rs []result) []string {
	var vs []string
	for _, r := range rs {
		vs = append(vs, r.Value)
	}
	return vs
}

func TestCodeMode(t *testing.T) {
	getOrder := functool.MustNew(functool.Config{Name: "get_order", Description: "Returns an order."},
		func(_ context.Context, in orderID) (order, error) {
			switch in.ID {
			case 1, 3:
				return order{ID: in.ID, Total: 100 * in.ID, Status: "open"}, nil
			case 2:
				return order{ID: 2, Total: 200, Status: "shipped"}, nil
			}
			return order{}, fmt.Errorf("no order %d", in.ID)
		})
	type person struct {
		Name string `json:"name"`
	}
	greet := functool.MustNew(functool.Config{Name: "greet", Description: "Greets a person."},
		func(_ context.Context, in person) (string, error) { return "Hello, " + in.Name, nil })

	mw, err := agentframework.CodeMode([]tool.Tool{getOrder, greet}, codemode.Config{
		ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS},
	})
	if err != nil {
		t.Fatal(err)
	}
	p := &scripted{}
	rs := ask(t, newAgent(p.run, mw), `import tools
total = sum(o['total'] for o in map(tools.get_order, (1, 2, 3)) if o['status'] == 'open')
total`+separator+"total + 1"+separator+`import tools
tools.greet('Aiko')`+separator+`import tools
try:
    tools.get_order(9)
except tools.ToolError as e:
    out = str(e)
out`)
	if got, want := values(rs), []string{"400", "401", "'Hello, Aiko'", "'no order 9'"}; !slices.Equal(got, want) || rs[0].ToolCalls != 3 {
		t.Errorf("values %q, want %q; tool calls of the first %d", got, want, rs[0].ToolCalls)
	}
	// The model sees one tool, whose description lists the tools.
	if len(p.tools) != 1 {
		t.Errorf("the model saw the tools %v, want only %s", p.tools, codemode.Name)
	}
	for _, want := range []string{"\nget_order(id: int)\n    Returns an order.\n    id: The number of the order.\n", "\ngreet(name: str)\n"} {
		if !strings.Contains(p.tools[codemode.Name], want) {
			t.Errorf("the description has no %q:\n%s", want, p.tools[codemode.Name])
		}
	}
}

// TestCodeModeRunsAreApart checks that each run of an agent has a Session of
// its own, which closes when the run ends, fails or is left.
func TestCodeModeRunsAreApart(t *testing.T) {
	var mu sync.Mutex
	var made []*codemode.Session
	*agentframework.TestHookSession = func(s *codemode.Session) {
		mu.Lock()
		defer mu.Unlock()
		made = append(made, s)
	}
	defer func() { *agentframework.TestHookSession = nil }()

	mw, err := agentframework.CodeMode(nil, codemode.Config{ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS}})
	if err != nil {
		t.Fatal(err)
	}
	p := &scripted{}
	a := newAgent(p.run, mw)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			if got := values(ask(t, a, fmt.Sprintf("x = %d", i)+separator+"x")); len(got) != 2 || got[1] != fmt.Sprint(i) {
				t.Errorf("run %d saw x = %q", i, got)
			}
		})
	}
	wg.Wait()
	// A later run does not see the names of the runs before.
	if rs := ask(t, a, "x"); rs[0].Exception == nil || rs[0].Exception.Type != "NameError" {
		t.Errorf("a later run: %+v", rs[0])
	}
	// A run that fails, and one that its caller leaves.
	failing := newAgent(func(context.Context, []*message.Message, ...agent.Option) iter.Seq2[*agent.ResponseUpdate, error] {
		return func(yield func(*agent.ResponseUpdate, error) bool) { yield(nil, errors.New("the provider is down")) }
	}, mw)
	if _, err := failing.RunText(t.Context(), "x = 1").Collect(); err == nil {
		t.Error("the run whose provider fails did not fail")
	}
	for range a.RunText(t.Context(), "x = 1"+separator+"x") {
		break
	}

	mu.Lock()
	defer mu.Unlock()
	if len(made) != 8+1+2 {
		t.Fatalf("%d Sessions, want one for each of the 11 runs", len(made))
	}
	for i, s := range made {
		if _, err := s.Run(t.Context(), "1"); err == nil {
			t.Errorf("the Session of run %d is open after the run", i)
		}
	}
}

// declared is a tool that the caller of the agent runs: it has no Call.
type declared struct{}

func (declared) Name() string        { return "declared" }
func (declared) Description() string { return "A tool that the caller runs." }
func (declared) Schema() any         { return nil }
func (declared) ReturnSchema() any   { return nil }

func TestCodeModeRefuses(t *testing.T) {
	type none struct{}
	ok := functool.MustNew(functool.Config{Name: "ok", Description: "Does nothing."},
		func(context.Context, none) (string, error) { return "", nil })
	for name, refused := range map[string]tool.Tool{
		"a tool that requires approval": tool.ApprovalRequiredFunc(ok),
		"a tool without Call":           declared{},
	} {
		if mw, err := agentframework.CodeMode([]tool.Tool{refused}, codemode.Config{}); err == nil || mw != nil {
			t.Errorf("%s: no error", name)
		}
	}
}
