package charmfantasy_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"charm.land/fantasy"
	"github.com/i2y/orochi"
	"github.com/i2y/orochi/stdlib"

	codemode "github.com/i2y/orochi-codemode"
	"github.com/i2y/orochi-codemode/charmfantasy"
)

// result is the part of orochi's Result that the tests read.
type result struct {
	Stop      string `json:"stop"`
	Value     string `json:"value"`
	ToolCalls int    `json:"tool_calls"`
	Exception *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"exception"`
}

func parse(t *testing.T, text string) result {
	t.Helper()
	var r result
	if err := json.Unmarshal([]byte(text), &r); err != nil {
		t.Errorf("not a Result in JSON: %v\n%s", err, text)
	}
	return r
}

// run runs code with ct, as the agent does when the model asks for it.
func run(t *testing.T, ct fantasy.AgentTool, id, code string) (fantasy.ToolResponse, result) {
	t.Helper()
	input, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := ct.Run(t.Context(), fantasy.ToolCall{ID: id, Name: ct.Info().Name, Input: string(input)})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return resp, parse(t, resp.Content)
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
	ct := charmfantasy.NewTool(e, codemode.Options{Description: codemode.Describe("", opts.Tools)})
	info := ct.Info()
	if info.Name != codemode.Name || !strings.Contains(info.Description, "\nlookup_order(order_id) returns") ||
		!slices.Equal(info.Required, []string{"code"}) || info.Parameters["code"] == nil || info.Parallel {
		t.Errorf("Info = %+v", info)
	}
	if resp, r := run(t, ct, "c1", "from tools import lookup_order\nsum(lookup_order(i)['total'] for i in (1000, 2000))"); resp.IsError || resp.Type != "text" || r.Value != "300" || r.ToolCalls != 2 {
		t.Errorf("a program that calls the Go function: %+v, %+v", resp, r)
	}
	// A program that does not finish is an error result, which has its Result.
	if resp, r := run(t, ct, "c2", "1/0"); !resp.IsError || r.Exception == nil || r.Exception.Type != "ZeroDivisionError" {
		t.Errorf("a program that raises: %+v, %+v", resp, r)
	}
	// Input that passes the checks of the agent, but whose code is no string.
	resp, err := ct.Run(t.Context(), fantasy.ToolCall{ID: "c3", Name: codemode.Name, Input: `{"code": 1}`})
	if err != nil || !resp.IsError || !strings.Contains(resp.Content, `"code"`) {
		t.Errorf("input whose code is no string: %+v, %v", resp, err)
	}

	plain := charmfantasy.NewTool(e, codemode.Options{Name: "python"})
	if info := plain.Info(); info.Name != "python" || info.Description != codemode.Describe("", nil) {
		t.Errorf("the defaults: %+v", info)
	}
}

// separator parts the programs of a prompt.
const separator = "\n===\n"

// scripted is a model that runs the programs of the prompt with the code tool,
// one at a time, and then answers with their results, a line for each. It
// keeps the tools that the agent gave it, and counts its calls.
type scripted struct {
	mu    sync.Mutex
	tools map[string]string
	calls int
}

func (m *scripted) Provider() string { return "scripted" }
func (m *scripted) Model() string    { return "scripted" }

func (m *scripted) GenerateObject(context.Context, fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	return nil, errors.New("scripted: no objects")
}

func (m *scripted) StreamObject(context.Context, fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	return nil, errors.New("scripted: no objects")
}

func (m *scripted) Generate(_ context.Context, call fantasy.Call) (*fantasy.Response, error) {
	content, reason := m.answer(call)
	return &fantasy.Response{Content: content, FinishReason: reason}, nil
}

func (m *scripted) Stream(_ context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	content, reason := m.answer(call)
	return func(yield func(fantasy.StreamPart) bool) {
		for _, c := range content {
			var parts []fantasy.StreamPart
			switch c := c.(type) {
			case fantasy.TextContent:
				parts = []fantasy.StreamPart{
					{Type: fantasy.StreamPartTypeTextStart, ID: "text"},
					{Type: fantasy.StreamPartTypeTextDelta, ID: "text", Delta: c.Text},
					{Type: fantasy.StreamPartTypeTextEnd, ID: "text"},
				}
			case fantasy.ToolCallContent:
				parts = []fantasy.StreamPart{{Type: fantasy.StreamPartTypeToolCall, ID: c.ToolCallID, ToolCallName: c.ToolName, ToolCallInput: c.Input}}
			}
			for _, p := range parts {
				if !yield(p) {
					return
				}
			}
		}
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: reason})
	}, nil
}

// answer is the response to call: a call of the code tool with the next
// program of the prompt, or the results of all of them.
func (m *scripted) answer(call fantasy.Call) (fantasy.ResponseContent, fantasy.FinishReason) {
	m.mu.Lock()
	m.calls++
	if m.tools == nil {
		m.tools = map[string]string{}
	}
	for _, t := range call.Tools {
		if f, ok := t.(fantasy.FunctionTool); ok {
			m.tools[f.Name] = f.Description
		}
	}
	m.mu.Unlock()
	var programs, results []string
	for _, msg := range call.Prompt {
		for _, part := range msg.Content {
			if text, ok := fantasy.AsMessagePart[fantasy.TextPart](part); ok && msg.Role == fantasy.MessageRoleUser {
				programs, results = strings.Split(text.Text, separator), nil
			}
			if r, ok := fantasy.AsMessagePart[fantasy.ToolResultPart](part); ok {
				results = append(results, outputText(r.Output))
			}
		}
	}
	if len(results) >= len(programs) {
		return fantasy.ResponseContent{fantasy.TextContent{Text: strings.Join(results, "\n")}}, fantasy.FinishReasonStop
	}
	input, _ := json.Marshal(map[string]string{"code": programs[len(results)]})
	return fantasy.ResponseContent{fantasy.ToolCallContent{
		ToolCallID: fmt.Sprintf("call%d", len(results)), ToolName: codemode.Name, Input: string(input),
	}}, fantasy.FinishReasonToolCalls
}

func (m *scripted) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// outputText is the text of the output of a tool, or of its error.
func outputText(out fantasy.ToolResultOutputContent) string {
	if text, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](out); ok {
		return text.Text
	}
	if e, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentError](out); ok && e.Error != nil {
		return e.Error.Error()
	}
	return fmt.Sprintf("%#v", out)
}

// down is a model whose provider is down.
type down struct{ scripted }

func (*down) Generate(context.Context, fantasy.Call) (*fantasy.Response, error) {
	return nil, errors.New("the provider is down")
}

func (*down) Stream(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
	return nil, errors.New("the provider is down")
}

// generate runs a once with prompt, by Stream when stream is set.
func generate(ctx context.Context, a fantasy.Agent, stream bool, prompt string) (*fantasy.AgentResult, error) {
	if stream {
		return a.Stream(ctx, fantasy.AgentStreamCall{Prompt: prompt})
	}
	return a.Generate(ctx, fantasy.AgentCall{Prompt: prompt})
}

// ask runs the programs in one run of a, and returns the Results of the
// programs, from the answer.
func ask(t *testing.T, a fantasy.Agent, stream bool, programs string) []result {
	t.Helper()
	res, err := generate(t.Context(), a, stream, programs)
	if err != nil {
		t.Errorf("the run failed: %v", err)
		return nil
	}
	var rs []result
	for line := range strings.SplitSeq(res.Response.Content.Text(), "\n") {
		rs = append(rs, parse(t, line))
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

type orderID struct {
	ID int `json:"id" description:"The number of the order."`
}

type order struct {
	ID     int    `json:"id"`
	Total  int    `json:"total"`
	Status string `json:"status"`
}

type person struct {
	Name string `json:"name"`
}

// shop returns the tools get_order and greet, and a func that returns the IDs
// of the calls of get_order.
func shop() ([]fantasy.AgentTool, func() []string) {
	var mu sync.Mutex
	var ids []string
	getOrder := fantasy.NewAgentTool("get_order", "Returns an order.",
		func(_ context.Context, in orderID, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			mu.Lock()
			ids = append(ids, call.ID)
			mu.Unlock()
			var o order
			switch in.ID {
			case 1, 3:
				o = order{ID: in.ID, Total: 100 * in.ID, Status: "open"}
			case 2:
				o = order{ID: 2, Total: 200, Status: "shipped"}
			default:
				return fantasy.NewTextErrorResponse(fmt.Sprintf("no order %d", in.ID)), nil
			}
			b, err := json.Marshal(o)
			return fantasy.NewTextResponse(string(b)), err
		})
	greet := fantasy.NewAgentTool("greet", "Greets a person.",
		func(_ context.Context, in person, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.NewTextResponse("Hello, " + in.Name), nil
		})
	return []fantasy.AgentTool{getOrder, greet}, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(ids)
	}
}

func TestCodeMode(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint("stream=", stream), func(t *testing.T) {
			tools, ids := shop()
			m := &scripted{}
			a, err := charmfantasy.CodeMode(m, tools, codemode.Config{ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS}})
			if err != nil {
				t.Fatal(err)
			}
			rs := ask(t, a, stream, `import tools
total = sum(o['total'] for o in map(tools.get_order, (1, 2, 3)) if o['status'] == 'open')
total`+separator+"total + 1"+separator+`import tools
tools.greet('Aiko')`+separator+`import tools
try:
    tools.get_order(9)
except tools.ToolError as e:
    out = str(e)
out`)
			if got, want := values(rs), []string{"400", "401", "'Hello, Aiko'", "'no order 9'"}; !slices.Equal(got, want) || rs[0].ToolCalls != 3 {
				t.Fatalf("values %q, want %q; the results %+v", got, want, rs)
			}
			// A call of a program has the ID of the call of the code tool, a
			// slash and a number.
			if got, want := ids(), []string{"call0/1", "call0/2", "call0/3", "call3/1"}; !slices.Equal(got, want) {
				t.Errorf("the IDs of the calls of get_order are %q, want %q", got, want)
			}
			// The model sees one tool, whose description lists the tools.
			if len(m.tools) != 1 {
				t.Errorf("the model saw the tools %v, want only %s", m.tools, codemode.Name)
			}
			for _, want := range []string{"\nget_order(id: int)\n    Returns an order.\n    id: The number of the order.\n", "\ngreet(name: str)\n"} {
				if !strings.Contains(m.tools[codemode.Name], want) {
					t.Errorf("the description has no %q:\n%s", want, m.tools[codemode.Name])
				}
			}
		})
	}
}

// TestCodeModeRunsAreApart checks that each run of the agent has a Session of
// its own, which closes when the run ends or fails.
func TestCodeModeRunsAreApart(t *testing.T) {
	var mu sync.Mutex
	var made []*codemode.Session
	*charmfantasy.TestHookSession = func(s *codemode.Session) {
		mu.Lock()
		defer mu.Unlock()
		made = append(made, s)
	}
	defer func() { *charmfantasy.TestHookSession = nil }()

	a, err := charmfantasy.CodeMode(&scripted{}, nil, codemode.Config{ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS}})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			if got := values(ask(t, a, i%2 == 1, fmt.Sprintf("x = %d", i)+separator+"x")); len(got) != 2 || got[1] != fmt.Sprint(i) {
				t.Errorf("run %d saw x = %q", i, got)
			}
		})
	}
	wg.Wait()
	// A later run does not see the names of the runs before.
	if rs := ask(t, a, false, "x"); len(rs) != 1 || rs[0].Exception == nil || rs[0].Exception.Type != "NameError" {
		t.Errorf("a later run: %+v", rs)
	}
	// Runs whose model fails, and one whose context has ended.
	failing, err := charmfantasy.CodeMode(&down{}, nil, codemode.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, stream := range []bool{false, true} {
		if _, err := generate(t.Context(), failing, stream, "x = 1"); err == nil {
			t.Errorf("a run whose model fails did not fail (stream %v)", stream)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := generate(ctx, a, false, "x = 1"); err == nil {
		t.Error("a run whose context has ended did not fail")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(made) != 8+1+2+1 {
		t.Fatalf("%d Sessions, want one for each of the 12 runs", len(made))
	}
	for i, s := range made {
		if _, err := s.Run(t.Context(), "1"); err == nil {
			t.Errorf("the Session of run %d is open after the run", i)
		}
	}
}

// TestCodeModeStopTurn checks that a tool of a program that ends the turn ends
// the turn of the agent once the program ends, and that the program can call
// no more tools.
func TestCodeModeStopTurn(t *testing.T) {
	deny := fantasy.NewAgentTool("deny", "Refuses, and ends the turn.",
		func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			resp := fantasy.NewTextResponse("denied")
			resp.StopTurn = true
			return resp, nil
		})
	var greeted atomic.Int32
	greet := fantasy.NewAgentTool("greet", "Greets a person.",
		func(_ context.Context, in person, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			greeted.Add(1)
			return fantasy.NewTextResponse("Hello, " + in.Name), nil
		})
	for _, stream := range []bool{false, true} {
		m := &scripted{}
		a, err := charmfantasy.CodeMode(m, []fantasy.AgentTool{deny, greet}, codemode.Config{ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS}})
		if err != nil {
			t.Fatal(err)
		}
		res, err := generate(t.Context(), a, stream, `import tools
out = [tools.deny()]
try:
    out.append(tools.greet('Aiko'))
except tools.ToolError as e:
    out.append(str(e))
out`+separator+"'the second program'")
		if err != nil {
			t.Fatalf("stream %v: the run failed: %v", stream, err)
		}
		if m.count() != 1 || len(res.Steps) != 1 {
			t.Errorf("stream %v: the model was asked %d times, in %d steps; want once", stream, m.count(), len(res.Steps))
		}
		results := res.Steps[len(res.Steps)-1].Content.ToolResults()
		if len(results) != 1 || !results[0].StopTurn {
			t.Fatalf("stream %v: the results of the step: %+v", stream, results)
		}
		if r := parse(t, outputText(results[0].Result)); r.Value != "['denied', 'a tool ended the turn of the agent, so the program can call no more tools']" {
			t.Errorf("stream %v: the program: %+v", stream, r)
		}
	}
	if n := greeted.Load(); n != 0 {
		t.Errorf("greet ran %d times after the turn had ended", n)
	}
}

func TestTool(t *testing.T) {
	type none struct{}
	picture := fantasy.NewAgentTool("picture", "Draws a picture.",
		func(context.Context, none, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.NewImageResponse([]byte("\x89PNG"), "image/png"), nil
		})
	broken := fantasy.NewParallelAgentTool("broken", "Fails.",
		func(context.Context, none, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.ToolResponse{}, errors.New("the disk is full")
		})
	panicky := fantasy.NewAgentTool("panicky", "Panics.",
		func(context.Context, none, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			panic("oops")
		})
	var gotID string
	greet := fantasy.NewAgentTool("greet", "Greets a person.",
		func(_ context.Context, in person, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			gotID = call.ID
			return fantasy.NewTextResponse("Hello, " + in.Name), nil
		})
	var tools []orochi.Tool
	for _, ft := range []fantasy.AgentTool{picture, broken, panicky, greet} {
		ot, err := charmfantasy.Tool(ft)
		if err != nil {
			t.Fatal(err)
		}
		if ot.Mutating == ft.Info().Parallel {
			t.Errorf("tool %s: Mutating %v, Parallel %v", ot.Name, ot.Mutating, ft.Info().Parallel)
		}
		tools = append(tools, ot)
	}
	if _, err := charmfantasy.Tool(nil); err == nil {
		t.Error("a nil tool: no error")
	}
	e, err := orochi.NewExecutor(orochi.ExecOptions{Stdlib: stdlib.FS, Tools: tools})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ct := charmfantasy.NewTool(e, codemode.Options{})
	resp, r := run(t, ct, "c7", `import tools
out = []
for f in (tools.picture, tools.broken, tools.panicky, tools.greet, lambda: tools.greet('Aiko')):
    try:
        out.append(f())
    except tools.ToolError as e:
        out.append(str(e))
out`)
	if resp.IsError || resp.StopTurn {
		t.Errorf("the response: %+v", resp)
	}
	var got []string
	if r.Value == "" || json.Unmarshal([]byte(strings.ReplaceAll(r.Value, "'", `"`)), &got) != nil || len(got) != 5 {
		t.Fatalf("the program: %+v", r)
	}
	for i, want := range []string{"the tool returned image/png, which a program cannot take; give the tool to the agent", "the disk is full", "the tool panicked: oops", "missing required parameter: name", "Hello, Aiko"} {
		if got[i] != want {
			t.Errorf("call %d: %q, want %q", i, got[i], want)
		}
	}
	// The calls that reach a tool are numbered; the one that misses a
	// parameter does not.
	if gotID != "c7/4" {
		t.Errorf("the ID of the call of greet is %q, want c7/4", gotID)
	}
}

func TestCodeModeRefuses(t *testing.T) {
	tools, _ := shop()
	for name, f := range map[string]func() (fantasy.Agent, error){
		"no model": func() (fantasy.Agent, error) { return charmfantasy.CodeMode(nil, tools, codemode.Config{}) },
		"a nil tool": func() (fantasy.Agent, error) {
			return charmfantasy.CodeMode(&scripted{}, []fantasy.AgentTool{nil}, codemode.Config{})
		},
		"two tools of one name": func() (fantasy.Agent, error) {
			return charmfantasy.CodeMode(&scripted{}, append(slices.Clone(tools), tools[0]), codemode.Config{})
		},
	} {
		if a, err := f(); err == nil || a != nil {
			t.Errorf("%s: no error", name)
		}
	}
}
