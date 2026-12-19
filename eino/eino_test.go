package eino

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/callbacks"
	"github.com/cloudwego/eino/components"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
	"github.com/i2y/orochi"
	"github.com/i2y/orochi/stdlib"

	codemode "github.com/i2y/orochi-codemode"
)

var withStdlib = orochi.ExecOptions{Stdlib: stdlib.FS}

type addIn struct {
	A int `json:"a" jsonschema:"required"`
	B int `json:"b,omitempty"`
}

func infer[I, O any](t *testing.T, name string, fn func(context.Context, I) (O, error)) tool.BaseTool {
	t.Helper()
	tl, err := utils.InferTool(name, name+" does it.", fn)
	if err != nil {
		t.Fatal(err)
	}
	return tl
}

func addTool(t *testing.T) tool.BaseTool {
	return infer(t, "add", func(_ context.Context, in addIn) (int, error) { return in.A + in.B, nil })
}

func tools(ts ...tool.BaseTool) compose.ToolsNodeConfig { return compose.ToolsNodeConfig{Tools: ts} }

// separator parts the programs of a question.
const separator = "\n===\n"

// scripted is a model that runs the programs of the question with the tool
// run_python, one at a time, and then answers with their results, a line for
// each.
type scripted struct {
	mu      sync.Mutex
	visible map[string]bool
}

func (m *scripted) Generate(_ context.Context, input []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	m.mu.Lock()
	if m.visible == nil {
		m.visible = map[string]bool{}
	}
	for _, ti := range model.GetCommonOptions(nil, opts...).Tools {
		m.visible[ti.Name+": "+ti.Desc] = true
	}
	m.mu.Unlock()
	var programs, results []string
	for _, msg := range input {
		switch msg.Role {
		case schema.User:
			programs = strings.Split(msg.Content, separator)
		case schema.Tool:
			results = append(results, msg.Content)
		}
	}
	if len(results) == len(programs) {
		return schema.AssistantMessage(strings.Join(results, "\n"), nil), nil
	}
	args, _ := json.Marshal(map[string]string{"code": programs[len(results)]})
	return schema.AssistantMessage("", []schema.ToolCall{
		{ID: fmt.Sprintf("call%d", len(results)), Function: schema.FunctionCall{Name: codemode.Name, Arguments: string(args)}},
	}), nil
}

func (m *scripted) Stream(ctx context.Context, input []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, input, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

func newAgent(t *testing.T, cfg *Config, handlers ...adk.ChatModelAgentMiddleware) (*adk.ChatModelAgent, *scripted) {
	t.Helper()
	mw, err := CodeMode(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	m := &scripted{}
	agent, err := adk.NewChatModelAgent(context.Background(), &adk.ChatModelAgentConfig{
		Name: "a", Description: "a", Model: m, Handlers: append(handlers, mw),
	})
	if err != nil {
		t.Fatal(err)
	}
	return agent, m
}

// ask runs the programs in an agent and returns the final answer.
func ask(ctx context.Context, agent adk.Agent, programs string, opts ...adk.AgentRunOption) (string, error) {
	return askMode(ctx, agent, false, programs, opts...)
}

func askMode(ctx context.Context, agent adk.Agent, stream bool, programs string, opts ...adk.AgentRunOption) (string, error) {
	events := adk.NewRunner(ctx, adk.RunnerConfig{Agent: agent, EnableStreaming: stream}).Query(ctx, programs, opts...)
	last := ""
	for {
		ev, ok := events.Next()
		if !ok {
			return last, nil
		}
		if ev.Err != nil {
			return last, ev.Err
		}
		if ev.Action != nil && ev.Action.Interrupted != nil {
			return last, errors.New("the agent was interrupted")
		}
		if ev.Output != nil && ev.Output.MessageOutput != nil {
			msg, err := ev.Output.MessageOutput.GetMessage()
			if err != nil {
				return last, err
			}
			last = msg.Content
		}
	}
}

// values are the values of the Results of an answer, one for each program.
func values(t *testing.T, answer string) []string {
	t.Helper()
	var vs []string
	for line := range strings.SplitSeq(answer, "\n") {
		var r struct {
			Value string `json:"value"`
		}
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("not a Result in JSON: %v\n%s", err, line)
		}
		vs = append(vs, r.Value)
	}
	return vs
}

// seen is what something that watches tool calls saw.
type seen struct {
	mu    sync.Mutex
	calls []string
}

func (s *seen) add(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, fmt.Sprintf(format, args...))
}

// watcher is a handler that sees tool calls, and refuses those of "drop".
type watcher struct {
	*adk.BaseChatModelAgentMiddleware
	seen
}

func (w *watcher) WrapInvokableToolCall(_ context.Context, next adk.InvokableToolCallEndpoint, tc *adk.ToolContext) (adk.InvokableToolCallEndpoint, error) {
	return func(ctx context.Context, args string, opts ...tool.Option) (string, error) {
		w.add("%s %s", tc.CallID, tc.Name)
		if tc.Name == "drop" {
			return "", errors.New("not allowed")
		}
		return next(ctx, args, opts...)
	}, nil
}

func (w *watcher) WrapStreamableToolCall(_ context.Context, next adk.StreamableToolCallEndpoint, tc *adk.ToolContext) (adk.StreamableToolCallEndpoint, error) {
	return func(ctx context.Context, args string, opts ...tool.Option) (*schema.StreamReader[string], error) {
		w.add("%s %s", tc.CallID, tc.Name)
		return next(ctx, args, opts...)
	}, nil
}

type streamTool struct{}

func (streamTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: "stream"}, nil
}

func (streamTool) StreamableRun(context.Context, string, ...tool.Option) (*schema.StreamReader[string], error) {
	return schema.StreamReaderFromArray([]string{"one ", "two"}), nil
}

// compact writes JSON arguments without spaces, as json.dumps does not.
func compact(args string) string {
	var b bytes.Buffer
	if json.Compact(&b, []byte(args)) != nil {
		return args
	}
	return b.String()
}

// TestCallsAreSeen checks that the callbacks, the middleware and the handlers
// see the calls inside a program, and that they can refuse one.
func TestCallsAreSeen(t *testing.T) {
	for _, stream := range []bool{false, true} {
		dropped := false
		drop := infer(t, "drop", func(context.Context, struct{}) (string, error) { dropped = true; return "dropped", nil })
		handler := &watcher{}
		var middleware, callback, failed seen
		cfg := &Config{
			ToolsNodeConfig: compose.ToolsNodeConfig{
				Tools: []tool.BaseTool{addTool(t), drop, streamTool{}},
				ToolCallMiddlewares: []compose.ToolMiddleware{{Invokable: func(next compose.InvokableToolEndpoint) compose.InvokableToolEndpoint {
					return func(ctx context.Context, in *compose.ToolInput) (*compose.ToolOutput, error) {
						middleware.add("%s %s %s", in.CallID, in.Name, compact(in.Arguments))
						return next(ctx, in)
					}
				}}},
			},
			Handlers:    []adk.ChatModelAgentMiddleware{handler},
			ExecOptions: withStdlib,
		}
		agent, m := newAgent(t, cfg, handler)
		cb := callbacks.NewHandlerBuilder().
			OnStartFn(func(ctx context.Context, info *callbacks.RunInfo, _ callbacks.CallbackInput) context.Context {
				if info.Component == components.ComponentOfTool {
					callback.add("%s", info.Name)
				}
				return ctx
			}).
			OnErrorFn(func(ctx context.Context, info *callbacks.RunInfo, _ error) context.Context {
				failed.add("%s", info.Name)
				return ctx
			}).Build()
		answer, err := askMode(context.Background(), agent, stream, `import tools
out = [tools.add(a=1, b=2), tools.add(b=2)]
try:
    tools.add(a="x")
except tools.ToolError:
    out.append("failed")
out`+separator+`import tools
out = []
try:
    tools.drop()
except tools.ToolError as e:
    out.append(str(e))
out.append(tools.stream())
out`, adk.WithCallbacks(cb))
		if err != nil {
			t.Fatal(err)
		}
		if got, want := values(t, answer), []string{"[3, 2, 'failed']", "['not allowed', 'one two']"}; !slices.Equal(got, want) || dropped {
			t.Errorf("stream %v: values %q, want %q; dropped %v", stream, got, want, dropped)
		}
		for _, c := range []struct {
			name      string
			got, want []string
		}{
			{"handler", handler.calls, []string{"call0 run_python", "call0/1 add", "call0/2 add", "call0/3 add", "call1 run_python", "call1/4 drop", "call1/5 stream"}},
			{"middleware", middleware.calls, []string{`call0/1 add {"a":1,"b":2}`, `call0/2 add {"b":2}`, `call0/3 add {"a":"x"}`, "call1/4 drop {}"}},
			{"callback", callback.calls, []string{"run_python", "add", "add", "add", "run_python", "stream"}},
			{"failed callback", failed.calls, []string{"add"}},
		} {
			if !slices.Equal(c.got, c.want) {
				t.Errorf("stream %v: the %s saw\n%q, want\n%q", stream, c.name, c.got, c.want)
			}
		}
		if len(m.visible) != 1 {
			t.Errorf("the model saw %d tools, want only run_python", len(m.visible))
		}
		for v := range m.visible {
			for _, want := range []string{"run_python: Runs a Python 3.14 program", "\nadd(a: int, b: int = ...)\n    add does it.\n", "\ndrop()\n", "\nstream()\n"} {
				if !strings.Contains(v, want) {
					t.Errorf("the tool that the model saw has no %q:\n%s", want, v)
				}
			}
		}
	}
}

// approve is a handler that asks a person before a call of "pay".
type approve struct {
	*adk.BaseChatModelAgentMiddleware
}

func (approve) WrapInvokableToolCall(_ context.Context, next adk.InvokableToolCallEndpoint, tc *adk.ToolContext) (adk.InvokableToolCallEndpoint, error) {
	if tc.Name != "pay" {
		return next, nil
	}
	return func(ctx context.Context, args string, opts ...tool.Option) (string, error) {
		if was, _, _ := tool.GetInterruptState[any](ctx); !was {
			return "", tool.Interrupt(ctx, "approve?")
		}
		return next(ctx, args, opts...)
	}, nil
}

func TestApprovalIsRefused(t *testing.T) {
	paid := false
	pay := infer(t, "pay", func(context.Context, struct{}) (string, error) { paid = true; return "paid", nil })
	ask1 := infer(t, "ask", func(ctx context.Context, _ struct{}) (string, error) { return "", tool.Interrupt(ctx, "sure?") })
	old := infer(t, "old", func(context.Context, struct{}) (string, error) { return "", compose.NewInterruptAndRerunErr("sure?") })
	agent, _ := newAgent(t, &Config{ToolsNodeConfig: tools(pay, ask1, old), Handlers: []adk.ChatModelAgentMiddleware{approve{}}, ExecOptions: withStdlib})
	answer, err := ask(context.Background(), agent, `import tools
out = []
for f in (tools.pay, tools.ask, tools.old):
    try:
        f()
    except tools.ToolError as e:
        out.append(str(e))
out`)
	if err != nil || strings.Count(answer, "needs the approval of a person") != 3 || paid {
		t.Fatalf("answer %s, paid %v (%v)", answer, paid, err)
	}
}

func TestSequential(t *testing.T) {
	for _, sequential := range []bool{true, false} {
		var now, most atomic.Int32
		slow := infer(t, "slow", func(context.Context, struct{}) (string, error) {
			n := now.Add(1)
			defer now.Add(-1)
			for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
			}
			time.Sleep(20 * time.Millisecond)
			return "", nil
		})
		cfg := &Config{ToolsNodeConfig: tools(slow), ExecOptions: withStdlib}
		cfg.ExecuteSequentially = sequential
		agent, _ := newAgent(t, cfg)
		if _, err := ask(context.Background(), agent, `import threading, tools
threads = [threading.Thread(target=tools.slow) for _ in range(4)]
for th in threads:
    th.start()
for th in threads:
    th.join()`); err != nil {
			t.Fatal(err)
		}
		if (most.Load() == 1) != sequential {
			t.Errorf("sequential %v: %d calls ran at once", sequential, most.Load())
		}
	}
}

// TestRunsAreApart checks that each run of an agent has a session of its own,
// which closes when the run ends or fails.
func TestRunsAreApart(t *testing.T) {
	var mu sync.Mutex
	var made []*session
	testHookSession = func(s *session) {
		mu.Lock()
		defer mu.Unlock()
		made = append(made, s)
	}
	defer func() { testHookSession = nil }()

	agent, _ := newAgent(t, &Config{ToolsNodeConfig: tools(addTool(t)), ExecOptions: withStdlib})
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			answer, err := ask(context.Background(), agent, fmt.Sprintf("x = %d", i)+separator+"x")
			if err != nil {
				t.Errorf("run %d: %v", i, err)
				return
			}
			if got := values(t, answer); len(got) != 2 || got[1] != fmt.Sprint(i) {
				t.Errorf("run %d saw x = %q", i, got)
			}
		})
	}
	wg.Wait()
	ctx, cancel := context.WithCancel(context.Background())
	stop := infer(t, "stop", func(ctx context.Context, _ struct{}) (string, error) { cancel(); return "", ctx.Err() })
	failing, _ := newAgent(t, &Config{ToolsNodeConfig: tools(stop), ExecOptions: withStdlib})
	if _, err := ask(ctx, failing, "import tools\ntools.stop()"); err == nil {
		t.Error("the run whose context ended did not fail")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(made) != 8+1 {
		t.Fatalf("%d sessions", len(made))
	}
	deadline := time.Now().Add(10 * time.Second)
	for i, s := range made {
		for !s.closed.Load() {
			if time.Now().After(deadline) {
				t.Fatalf("session %d stayed open", i)
			}
			time.Sleep(time.Millisecond)
		}
	}
}

func TestBadArgumentsReachTheModel(t *testing.T) {
	mw, err := CodeMode(context.Background(), &Config{ToolsNodeConfig: tools(addTool(t)), ExecOptions: withStdlib})
	if err != nil {
		t.Fatal(err)
	}
	_, rc, err := mw.BeforeAgent(context.Background(), &adk.ChatModelAgentContext{})
	if err != nil {
		t.Fatal(err)
	}
	out, err := rc.Tools[0].(tool.InvokableTool).InvokableRun(context.Background(), "nonsense")
	if err != nil || !strings.Contains(out, `the arguments are not {\"code\"`) {
		t.Fatalf("got %s, %v", out, err)
	}
}

type imageTool struct{ streamTool }

func (imageTool) InvokableRun(context.Context, *schema.ToolArgument, ...tool.Option) (*schema.ToolResult, error) {
	return nil, nil
}

func TestConfigErrors(t *testing.T) {
	same := func(name string) tool.BaseTool {
		return infer(t, name, func(context.Context, struct{}) (string, error) { return "", nil })
	}
	for name, cfg := range map[string]*Config{
		"nil":                     nil,
		"no tools":                {ExecOptions: withStdlib},
		"images":                  {ToolsNodeConfig: tools(imageTool{})},
		"one Python name for two": {ToolsNodeConfig: tools(same("get-x"), same("get_x"))},
		"a Go function without Call": {ToolsNodeConfig: tools(addTool(t)), ExecOptions: orochi.ExecOptions{
			Tools: []orochi.Tool{{Name: "broken"}},
		}},
	} {
		if mw, err := CodeMode(context.Background(), cfg); err == nil || mw != nil {
			t.Errorf("%s: got %v, %v", name, mw, err)
		}
	}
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
	rp := NewTool(e, codemode.Options{Description: codemode.Describe("", opts.Tools)})
	info, err := rp.Info(context.Background())
	if err != nil || info.Name != codemode.Name || !strings.Contains(info.Desc, "\nlookup_order(order_id) returns") {
		t.Fatalf("Info = %+v, %v", info, err)
	}
	agent, err := adk.NewChatModelAgent(context.Background(), &adk.ChatModelAgentConfig{
		Name: "a", Description: "a", Model: &scripted{},
		ToolsConfig: adk.ToolsConfig{ToolsNodeConfig: tools(rp)},
	})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := ask(context.Background(), agent, "from tools import lookup_order\nsum(lookup_order(i)['total'] for i in (1000, 2000))")
	if err != nil {
		t.Fatal(err)
	}
	if got := values(t, answer); !slices.Equal(got, []string{"300"}) {
		t.Errorf("values %q, want [300]", got)
	}
	plain, _ := NewTool(e, codemode.Options{Name: "python"}).Info(context.Background())
	if plain.Name != "python" || plain.Desc != codemode.Describe("", nil) {
		t.Errorf("the defaults: %+v", plain)
	}
}
