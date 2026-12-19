package adk_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"strings"
	"testing"

	"github.com/i2y/orochi"
	"github.com/i2y/orochi/stdlib"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/genai"

	codemode "github.com/i2y/orochi-codemode"
	"github.com/i2y/orochi-codemode/adk"
)

// scriptedModel stands in for the LLM: it calls the tool with a program, and
// when the response of the tool comes back, it answers with text.
type scriptedModel struct{ tool, code string }

func (scriptedModel) Name() string                     { return "scripted" }
func (scriptedModel) Capabilities() model.Capabilities { return model.Capabilities{} }

func (m scriptedModel) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		last := req.Contents[len(req.Contents)-1]
		part := genai.NewPartFromText("done")
		if last.Parts[0].FunctionResponse == nil {
			part = genai.NewPartFromFunctionCall(m.tool, map[string]any{"code": m.code})
		}
		yield(&model.LLMResponse{Content: genai.NewContentFromParts([]*genai.Part{part}, genai.RoleModel)}, nil)
	}
}

// run lets an agent with the tool ct answer one question, and returns the
// response that the tool gave to the model, the state of the session after,
// and the last text of the model.
func run(t *testing.T, ct tool.Tool, code string) (map[string]any, session.State, string) {
	t.Helper()
	a, err := llmagent.New(llmagent.Config{
		Name: "orders", Model: scriptedModel{ct.Name(), code}, Tools: []tool.Tool{ct},
	})
	if err != nil {
		t.Fatal(err)
	}
	sessions := session.InMemoryService()
	r, err := runner.New(runner.Config{AppName: "test", Agent: a, SessionService: sessions, AutoCreateSession: true})
	if err != nil {
		t.Fatal(err)
	}
	var response map[string]any
	var text string
	question := genai.NewContentFromText("question", genai.RoleUser)
	for event, err := range r.Run(t.Context(), "user", "session", question, agent.RunConfig{}) {
		if err != nil {
			t.Fatalf("the agent failed: %v", err)
		}
		if event.Content == nil {
			continue
		}
		for _, p := range event.Content.Parts {
			if p.FunctionResponse != nil {
				response = p.FunctionResponse.Response
			}
			if p.Text != "" {
				text = p.Text
			}
		}
	}
	if response == nil {
		t.Fatal("the tool gave no response")
	}
	got, err := sessions.Get(t.Context(), &session.GetRequest{AppName: "test", UserID: "user", SessionID: "session"})
	if err != nil {
		t.Fatal(err)
	}
	return response, got.Session.State(), text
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
	ct, s, err := adk.CodeMode([]tool.Tool{getOrder, remember}, codemode.Config{
		ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, want := range []string{
		"\nget_order(id: int)\n    Returns an order.\n    id: The number of the order.\n",
		"\nremember(key: str, value: str)\n    Keeps a note in the session.\n",
	} {
		if !strings.Contains(ct.Description(), want) {
			t.Errorf("Description has no %q:\n%s", want, ct.Description())
		}
	}

	res, state, _ := run(t, ct, `import tools
total = sum(tools.get_order(id=i)["total"] for i in (1, 2, 3))
tools.remember(key="total", value=str(total))["kept"] + " " + str(total)`)
	if res["stop"] != "finished" || res["value"] != "'total 600'" || res["tool_calls"] != float64(4) {
		t.Errorf("a program that calls the tools: %v", res)
	}
	if v, err := state.Get("total"); err != nil || v != "600" {
		t.Errorf("the state that a tool of the program set: %v, %v", v, err)
	}

	res, _, _ = run(t, ct, "import tools\ntools.get_order(id=9)")
	exc, _ := res["exception"].(map[string]any)
	if exc["type"] != "tools.ToolError" || !strings.Contains(fmt.Sprint(exc["message"]), "no order 9") {
		t.Errorf("a tool that fails: %v", res)
	}
}

func TestCodeModeConfirmation(t *testing.T) {
	refund := mustTool(t, functiontool.Config{Name: "refund", Description: "Refunds an order.", RequireConfirmation: true},
		func(_ agent.Context, in orderID) (string, error) { return "refunded", nil })
	ct, s, err := adk.CodeMode([]tool.Tool{refund}, codemode.Config{ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// The call fails in the program, which goes on, and the agent does not
	// stop to ask for a confirmation of the program: the model answers.
	res, _, text := run(t, ct, `import tools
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
		if _, _, err := adk.CodeMode([]tool.Tool{refused}, codemode.Config{}); err == nil {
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
