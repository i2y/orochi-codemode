package adk_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"strings"
	"sync"
	"testing"

	"github.com/i2y/orochi"
	"github.com/i2y/orochi/stdlib"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/plugin"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/genai"

	codemode "github.com/i2y/orochi-codemode"
	"github.com/i2y/orochi-codemode/adk"
)

// separator parts the programs of a question.
const separator = "\n===\n"

// scriptedModel stands in for the LLM: it runs the programs of the question
// with the tool, one at a time, and then answers "done". It keeps the tools
// that the agent offered it.
type scriptedModel struct {
	tool    string
	mu      sync.Mutex
	offered map[string]string
}

func (*scriptedModel) Name() string                     { return "scripted" }
func (*scriptedModel) Capabilities() model.Capabilities { return model.Capabilities{} }

func (m *scriptedModel) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	m.mu.Lock()
	if m.offered == nil {
		m.offered = map[string]string{}
	}
	if req.Config != nil {
		for _, t := range req.Config.Tools {
			for _, d := range t.FunctionDeclarations {
				m.offered[d.Name] = d.Description
			}
		}
	}
	m.mu.Unlock()
	var programs []string
	done := 0
	for _, c := range req.Contents {
		for _, p := range c.Parts {
			switch {
			case p.FunctionResponse != nil:
				done++
			case c.Role == genai.RoleUser && p.Text != "":
				programs, done = strings.Split(p.Text, separator), 0
			}
		}
	}
	return func(yield func(*model.LLMResponse, error) bool) {
		part := genai.NewPartFromText("done")
		if done < len(programs) {
			part = genai.NewPartFromFunctionCall(m.tool, map[string]any{"code": programs[done]})
		}
		yield(&model.LLMResponse{Content: genai.NewContentFromParts([]*genai.Part{part}, genai.RoleModel)}, nil)
	}
}

// newRunner returns the runner of an agent with the model m, and its
// sessions.
func newRunner(t *testing.T, m model.LLM, tools []tool.Tool, toolsets []tool.Toolset, plugins ...*plugin.Plugin) (*runner.Runner, session.Service) {
	t.Helper()
	a, err := llmagent.New(llmagent.Config{Name: "orders", Model: m, Tools: tools, Toolsets: toolsets})
	if err != nil {
		t.Fatal(err)
	}
	sessions := session.InMemoryService()
	r, err := runner.New(runner.Config{
		AppName: "test", Agent: a, SessionService: sessions, AutoCreateSession: true,
		PluginConfig: runner.PluginConfig{Plugins: plugins},
	})
	if err != nil {
		t.Fatal(err)
	}
	return r, sessions
}

// ask runs the programs as one question in the session id, and returns the
// responses of the tool to the model and the last text of the model.
func ask(ctx context.Context, r *runner.Runner, id, programs string) ([]map[string]any, string, error) {
	var responses []map[string]any
	var text string
	question := genai.NewContentFromText(programs, genai.RoleUser)
	for event, err := range r.Run(ctx, "user", id, question, agent.RunConfig{}) {
		if err != nil {
			return responses, text, err
		}
		if event.Content == nil {
			continue
		}
		for _, p := range event.Content.Parts {
			if p.FunctionResponse != nil {
				responses = append(responses, p.FunctionResponse.Response)
			}
			if p.Text != "" {
				text = p.Text
			}
		}
	}
	return responses, text, nil
}

// run lets an agent with the tool ct answer one question, the program code,
// and returns the response that the tool gave to the model, the state of the
// session after, and the last text of the model.
func run(t *testing.T, ct tool.Tool, code string) (map[string]any, session.State, string) {
	t.Helper()
	r, sessions := newRunner(t, &scriptedModel{tool: ct.Name()}, []tool.Tool{ct}, nil)
	return answer(t, r, sessions, code)
}

// runCodeMode is run for an agent with the Toolset ts.
func runCodeMode(t *testing.T, ts *adk.Toolset, code string) (map[string]any, session.State, string) {
	t.Helper()
	r, sessions := newRunner(t, &scriptedModel{tool: codemode.Name}, nil, []tool.Toolset{ts}, ts.Plugin())
	return answer(t, r, sessions, code)
}

func answer(t *testing.T, r *runner.Runner, sessions session.Service, code string) (map[string]any, session.State, string) {
	t.Helper()
	responses, text, err := ask(t.Context(), r, "session", code)
	if err != nil {
		t.Fatalf("the agent failed: %v", err)
	}
	if len(responses) == 0 {
		t.Fatal("the tool gave no response")
	}
	got, err := sessions.Get(t.Context(), &session.GetRequest{AppName: "test", UserID: "user", SessionID: "session"})
	if err != nil {
		t.Fatal(err)
	}
	return responses[len(responses)-1], got.Session.State(), text
}

var lookupOrder = orochi.Tool{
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
		if in.OrderID > 2000 {
			return "", fmt.Errorf("no order %d", in.OrderID)
		}
		return fmt.Sprintf(`{"id": %d, "total": %d}`, in.OrderID, in.OrderID/10), nil
	},
}

func TestNewTool(t *testing.T) {
	opts := orochi.ExecOptions{Stdlib: stdlib.FS, Tools: []orochi.Tool{lookupOrder}}
	e, err := orochi.NewExecutor(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ct, err := adk.NewTool(e, codemode.Options{Description: codemode.Describe("", opts.Tools)})
	if err != nil {
		t.Fatal(err)
	}
	if ct.Name() != codemode.Name || !strings.Contains(ct.Description(), "\nlookup_order(order_id) returns") {
		t.Errorf("Name = %q, Description =\n%s", ct.Name(), ct.Description())
	}
	res, _, _ := run(t, ct, "from tools import lookup_order\nsum(lookup_order(i)['total'] for i in (1000, 2000))")
	if res["stop"] != "finished" || res["value"] != "300" || res["tool_calls"] != float64(2) {
		t.Errorf("a program that calls the Go function: %v", res)
	}
	// An exception of the program is a response for the model, not an error
	// of the tool, which would end the run.
	res, _, _ = run(t, ct, "from tools import lookup_order\nlookup_order(4000)")
	exc, _ := res["exception"].(map[string]any)
	if res["stop"] != "exception" || exc["type"] != "tools.ToolError" || exc["message"] != "no order 4000" {
		t.Errorf("a program whose call fails: %v", res)
	}

	plain, err := adk.NewTool(e, codemode.Options{Name: "python"})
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
	ID    int `json:"id"`
	Total int `json:"total"`
}

type note struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

func mustTool[In, Out any](t *testing.T, cfg functiontool.Config, f functiontool.Func[In, Out]) tool.Tool {
	t.Helper()
	ft, err := functiontool.New(cfg, f)
	if err != nil {
		t.Fatal(err)
	}
	return ft
}

func TestCodeMode(t *testing.T) {
	getOrder := mustTool(t, functiontool.Config{Name: "get_order", Description: "Returns an order."},
		func(_ agent.Context, in orderID) (order, error) {
			if in.ID > 3 {
				return order{}, fmt.Errorf("no order %d", in.ID)
			}
			return order{ID: in.ID, Total: 100 * in.ID}, nil
		})
	// remember writes to the state of the session, through the agent.Context
	// of the call of the program.
	remember := mustTool(t, functiontool.Config{Name: "remember", Description: "Keeps a note in the session."},
		func(ctx agent.Context, in note) (map[string]any, error) {
			if err := ctx.State().Set(in.Key, in.Value); err != nil {
				return nil, err
			}
			return map[string]any{"kept": in.Key}, nil
		})
	ts, err := adk.CodeMode([]tool.Tool{getOrder, remember}, codemode.Config{
		ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS},
	})
	if err != nil {
		t.Fatal(err)
	}
	m := &scriptedModel{tool: codemode.Name}
	r, sessions := newRunner(t, m, nil, []tool.Toolset{ts}, ts.Plugin())
	responses, _, err := ask(t.Context(), r, "session", `import tools
total = sum(tools.get_order(id=i)["total"] for i in (1, 2, 3))
tools.remember(key="total", value=str(total))["kept"] + " " + str(total)`+separator+"total + 1"+separator+"import tools\ntools.get_order(id=9)")
	if err != nil || len(responses) != 3 {
		t.Fatalf("%d responses, %v", len(responses), err)
	}
	if res := responses[0]; res["stop"] != "finished" || res["value"] != "'total 600'" || res["tool_calls"] != float64(4) {
		t.Errorf("a program that calls the tools: %v", res)
	}
	// The names of a program stay for the next programs of the invocation.
	if res := responses[1]; res["value"] != "601" {
		t.Errorf("the next program: %v", res)
	}
	exc, _ := responses[2]["exception"].(map[string]any)
	if exc["type"] != "tools.ToolError" || !strings.Contains(fmt.Sprint(exc["message"]), "no order 9") {
		t.Errorf("a tool that fails: %v", responses[2])
	}
	got, err := sessions.Get(t.Context(), &session.GetRequest{AppName: "test", UserID: "user", SessionID: "session"})
	if err != nil {
		t.Fatal(err)
	}
	if v, err := got.Session.State().Get("total"); err != nil || v != "600" {
		t.Errorf("the state that a tool of the program set: %v, %v", v, err)
	}
	// The model sees one tool, whose description lists the tools.
	if len(m.offered) != 1 {
		t.Errorf("the model saw the tools %v, want only %s", m.offered, codemode.Name)
	}
	for _, want := range []string{
		"\nget_order(id: int)\n    Returns an order.\n    id: The number of the order.\n",
		"\nremember(key: str, value: str)\n    Keeps a note in the session.\n",
	} {
		if !strings.Contains(m.offered[codemode.Name], want) {
			t.Errorf("the description has no %q:\n%s", want, m.offered[codemode.Name])
		}
	}
	// The next invocation of the conversation has a Session of its own.
	responses, _, err = ask(t.Context(), r, "session", "total")
	if exc, _ := responses[0]["exception"].(map[string]any); err != nil || exc["type"] != "NameError" {
		t.Errorf("the next invocation: %v, %v", responses, err)
	}
	if n := adk.OpenRuns(ts); n != 0 {
		t.Errorf("%d Sessions are open after the invocations", n)
	}
}

// TestCodeModeRunsAreApart checks that each invocation has a Session of its
// own, which closes when the invocation ends, fails or is left.
func TestCodeModeRunsAreApart(t *testing.T) {
	var mu sync.Mutex
	var made []*codemode.Session
	*adk.TestHookSession = func(s *codemode.Session) {
		mu.Lock()
		defer mu.Unlock()
		made = append(made, s)
	}
	defer func() { *adk.TestHookSession = nil }()

	ts, err := adk.CodeMode(nil, codemode.Config{ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS}})
	if err != nil {
		t.Fatal(err)
	}
	r, _ := newRunner(t, &scriptedModel{tool: codemode.Name}, nil, []tool.Toolset{ts}, ts.Plugin())
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			responses, _, err := ask(t.Context(), r, fmt.Sprint("session", i), fmt.Sprintf("x = %d", i)+separator+"x")
			if err != nil || len(responses) != 2 || responses[1]["value"] != fmt.Sprint(i) {
				t.Errorf("invocation %d saw %v, %v", i, responses, err)
			}
		})
	}
	wg.Wait()
	failing, _ := newRunner(t, failingModel{}, nil, []tool.Toolset{ts}, ts.Plugin())
	if _, _, err := ask(t.Context(), failing, "failing", "x = 1"); err == nil {
		t.Error("the invocation whose model fails did not fail")
	}
	for range r.Run(t.Context(), "user", "left", genai.NewContentFromText("x = 1", genai.RoleUser), agent.RunConfig{}) {
		break
	}

	mu.Lock()
	defer mu.Unlock()
	if len(made) != 8+2 {
		t.Fatalf("%d Sessions, want one for each of the 10 invocations", len(made))
	}
	for i, s := range made {
		if _, err := s.Run(t.Context(), "1"); err == nil {
			t.Errorf("the Session of invocation %d is open after it", i)
		}
	}
	if n := adk.OpenRuns(ts); n != 0 {
		t.Errorf("%d Sessions are open after the invocations", n)
	}
}

// failingModel is a model whose calls fail.
type failingModel struct{}

func (failingModel) Name() string                     { return "failing" }
func (failingModel) Capabilities() model.Capabilities { return model.Capabilities{} }
func (failingModel) GenerateContent(context.Context, *model.LLMRequest, bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) { yield(nil, errors.New("the model is down")) }
}

// TestCodeModeResumedRun checks that a Session stays open while a run of its
// invocation goes on, such as one that started with the answer to a
// confirmation before the first run ended.
func TestCodeModeResumedRun(t *testing.T) {
	var made []*codemode.Session
	*adk.TestHookSession = func(s *codemode.Session) { made = append(made, s) }
	defer func() { *adk.TestHookSession = nil }()
	ts, err := adk.CodeMode(nil, codemode.Config{ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS}})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := adk.Open(ts, "e-1"); err != nil {
			t.Fatal(err)
		}
	}
	if len(made) != 1 {
		t.Fatalf("%d Sessions for one invocation", len(made))
	}
	adk.Release(ts, "e-1")
	if _, err := made[0].Run(t.Context(), "x = 1"); err != nil {
		t.Errorf("the Session closed while a run of its invocation goes on: %v", err)
	}
	adk.Release(ts, "e-1")
	if _, err := made[0].Run(t.Context(), "x"); err == nil {
		t.Error("the Session is open after the last run of its invocation")
	}
	adk.Release(ts, "e-2") // An invocation that the Plugin did not open.
	if n := adk.OpenRuns(ts); n != 0 {
		t.Errorf("%d Sessions are open", n)
	}
}

func TestCodeModeWithoutPlugin(t *testing.T) {
	ts, err := adk.CodeMode(nil, codemode.Config{ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS}})
	if err != nil {
		t.Fatal(err)
	}
	r, _ := newRunner(t, &scriptedModel{tool: codemode.Name}, nil, []tool.Toolset{ts})
	if _, _, err := ask(t.Context(), r, "session", "1"); err == nil || !strings.Contains(err.Error(), "add the Plugin of the Toolset to the runner") {
		t.Errorf("an invocation without the Plugin: %v", err)
	}
}

func TestCodeModeConfirmation(t *testing.T) {
	refund := mustTool(t, functiontool.Config{Name: "refund", Description: "Refunds an order.", RequireConfirmation: true},
		func(_ agent.Context, in orderID) (string, error) { return "refunded", nil })
	ts, err := adk.CodeMode([]tool.Tool{refund}, codemode.Config{ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS}})
	if err != nil {
		t.Fatal(err)
	}
	// The call fails in the program, which goes on, and the agent does not
	// stop to ask for a confirmation of the program: the model answers.
	res, _, text := runCodeMode(t, ts, `import tools
try:
    tools.refund(id=1)
except tools.ToolError as e:
    answer = str(e)
answer`)
	if res["stop"] != "finished" || !strings.Contains(fmt.Sprint(res["value"]), "a program cannot wait for") {
		t.Errorf("a tool that asks for a confirmation: %v", res)
	}
	if text != "done" {
		t.Errorf("the agent stopped after the program: the last text is %q", text)
	}
}

// declared is a tool that ADK cannot run as a function.
type declared struct{}

func (declared) Name() string        { return "declared" }
func (declared) Description() string { return "Not a function." }
func (declared) IsLongRunning() bool { return false }

func TestCodeModeRefuses(t *testing.T) {
	type none struct{}
	long := mustTool(t, functiontool.Config{Name: "slow", Description: "Takes a day.", IsLongRunning: true},
		func(agent.Context, none) (string, error) { return "started", nil })
	for name, refused := range map[string]tool.Tool{"a long-running tool": long, "a tool that is not a function": declared{}} {
		if ts, err := adk.CodeMode([]tool.Tool{refused}, codemode.Config{}); err == nil || ts != nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// weather is a function tool whose parameters are a genai.Schema.
type weather struct{}

func (weather) Name() string        { return "weather" }
func (weather) Description() string { return "Returns the weather." }
func (weather) IsLongRunning() bool { return false }
func (weather) Declaration() *genai.FunctionDeclaration {
	return &genai.FunctionDeclaration{Name: "weather", Description: "Returns the weather.", Parameters: &genai.Schema{
		Type:       genai.TypeObject,
		Properties: map[string]*genai.Schema{"city": {Type: genai.TypeString, Description: "The city."}},
		Required:   []string{"city"},
	}}
}
func (weather) Run(agent.Context, any) (map[string]any, error) {
	return map[string]any{"sky": "clear"}, nil
}

func TestToolGenaiSchema(t *testing.T) {
	ot, err := adk.Tool(weather{})
	if err != nil {
		t.Fatal(err)
	}
	if want := "weather(city: str)\n    Returns the weather.\n    city: The city."; ot.Description != want {
		t.Errorf("Description =\n%s\nwant\n%s", ot.Description, want)
	}
	// Outside a call of the agent, the tool has no agent.Context to run in.
	if _, err := ot.Call(context.Background(), `{"city": "Kyoto"}`); err == nil || errors.Is(err, context.Canceled) {
		t.Errorf("a call outside the agent: %v", err)
	}
}
