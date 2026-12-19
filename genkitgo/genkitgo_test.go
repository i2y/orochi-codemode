package genkitgo_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/firebase/genkit/go/ai"
	"github.com/firebase/genkit/go/genkit"
	"github.com/i2y/orochi"
	"github.com/i2y/orochi/stdlib"

	codemode "github.com/i2y/orochi-codemode"
	"github.com/i2y/orochi-codemode/genkitgo"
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
		return fmt.Sprintf(`{"id": %d, "total": %d}`, in.OrderID, in.OrderID/10), nil
	},
}

func executor(t *testing.T) *orochi.Executor {
	t.Helper()
	e, err := orochi.NewExecutor(orochi.ExecOptions{Stdlib: stdlib.FS, Tools: []orochi.Tool{lookupOrder}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

// call calls tool as Genkit does when the model asks for it.
func call(t *testing.T, tool ai.Tool, code string) result {
	t.Helper()
	out, err := tool.RunRaw(t.Context(), map[string]any{"code": code})
	if err != nil {
		t.Fatalf("RunRaw: %v", err)
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("the output is not JSON: %v", err)
	}
	var r result
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatalf("not a Result in JSON: %v\n%s", err, b)
	}
	return r
}

func TestNewTool(t *testing.T) {
	e := executor(t)
	tool := genkitgo.NewTool(e, codemode.Options{Description: codemode.Describe("", []orochi.Tool{lookupOrder})})
	def := tool.Definition()
	if def.Name != codemode.Name || !strings.Contains(def.Description, "\nlookup_order(order_id) returns") {
		t.Errorf("Name = %q, Description =\n%s", def.Name, def.Description)
	}
	schema, err := json.Marshal(def.InputSchema)
	if err != nil || !strings.Contains(string(schema), `"code"`) ||
		!strings.Contains(string(schema), `"description":"The Python program to run."`) ||
		!strings.Contains(string(schema), `"required":["code"]`) {
		t.Errorf("InputSchema = %s, %v", schema, err)
	}
	if r := call(t, tool, "from tools import lookup_order\nsum(lookup_order(i)['total'] for i in (1000, 2000))"); r.Value != "300" || r.ToolCalls != 2 {
		t.Errorf("a program that calls the Go function: %+v", r)
	}

	plain := genkitgo.NewTool(e, codemode.Options{Name: "python"})
	if plain.Definition().Name != "python" || plain.Definition().Description != codemode.Describe("", nil) {
		t.Errorf("the defaults: Name = %q, Description =\n%s", plain.Definition().Name, plain.Definition().Description)
	}
}

type orderID struct {
	ID int `json:"id" jsonschema_description:"The number of the order."`
}

type order struct {
	ID     int    `json:"id"`
	Total  int    `json:"total"`
	Status string `json:"status"`
}

func TestCodeMode(t *testing.T) {
	getOrder := ai.NewTool("get_order", "Returns an order.",
		func(_ *ai.ToolContext, in orderID) (order, error) {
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
	greet := ai.NewTool("greet", "Greets a person.",
		func(_ *ai.ToolContext, in person) (string, error) { return "Hello, " + in.Name, nil })
	asked := false
	ask := ai.NewTool("ask", "Asks a person.",
		func(tc *ai.ToolContext, _ struct{}) (string, error) { asked = true; return "", tc.Interrupt(nil) })

	tool, s, err := genkitgo.CodeMode([]ai.Tool{getOrder, greet, ask}, codemode.Config{
		ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, want := range []string{"\nget_order(id: int)\n    Returns an order.\n    id: The number of the order.\n", "\ngreet(name: str)\n"} {
		if !strings.Contains(tool.Definition().Description, want) {
			t.Errorf("Description has no %q:\n%s", want, tool.Definition().Description)
		}
	}
	if r := call(t, tool, "import tools\nsum(o['total'] for o in map(tools.get_order, (1, 2, 3)) if o['status'] == 'open')"); r.Value != "400" || r.ToolCalls != 3 {
		t.Errorf("a program that calls a tool three times: %+v", r)
	}
	if r := call(t, tool, "import tools\ntools.greet('Aiko')"); r.Value != "'Hello, Aiko'" {
		t.Errorf("a tool that returns a string: %+v", r)
	}
	r := call(t, tool, "import tools\ntools.get_order(9)")
	if r.Exception == nil || r.Exception.Type != "tools.ToolError" || r.Exception.Message != "no order 9" {
		t.Errorf("a tool that fails: %+v", r)
	}
	r = call(t, tool, "import tools\ntools.ask()")
	if r.Exception == nil || r.Exception.Type != "tools.ToolError" || !asked ||
		r.Exception.Message != "the tool interrupts to wait for an answer, which a program cannot wait for; give the tool to the agent" {
		t.Errorf("a tool that interrupts: %+v (asked %v)", r, asked)
	}
}

func TestCodeModeRefuses(t *testing.T) {
	picture := ai.NewMultipartTool("picture", "Draws a picture.",
		func(*ai.ToolContext, struct{}) (*ai.MultipartToolResponse, error) {
			return &ai.MultipartToolResponse{Output: "drawn", Content: []*ai.Part{ai.NewMediaPart("image/png", "data:image/png;base64,AA==")}}, nil
		})
	for name, tools := range map[string][]ai.Tool{
		"multipart": {picture},
		"nil":       {nil},
	} {
		if tool, s, err := genkitgo.CodeMode(tools, codemode.Config{}); err == nil || tool != nil || s != nil {
			t.Errorf("%s: got %v, %v, %v", name, tool, s, err)
		} else {
			t.Logf("%s: %v", name, err)
		}
	}
}

func TestGenerateLoop(t *testing.T) {
	ctx := t.Context()
	e := executor(t)
	tool := genkitgo.NewTool(e, codemode.Options{Description: codemode.Describe("", []orochi.Tool{lookupOrder})})
	g := genkit.Init(ctx)

	var output map[string]any
	calls := 0
	scripted := genkit.DefineModel(g, "test/scripted",
		&ai.ModelOptions{Supports: &ai.ModelSupports{Multiturn: true, Tools: true}},
		func(ctx context.Context, req *ai.ModelRequest, cb ai.ModelStreamCallback) (*ai.ModelResponse, error) {
			calls++
			last := req.Messages[len(req.Messages)-1]
			for _, p := range last.Content {
				if p.IsToolResponse() {
					output, _ = p.ToolResponse.Output.(map[string]any)
					return &ai.ModelResponse{Message: ai.NewModelTextMessage("done")}, nil
				}
			}
			request := &ai.ToolRequest{
				Name: "run_python", Ref: "1",
				Input: map[string]any{"code": "from tools import lookup_order\nsum(lookup_order(i)['total'] for i in (1000, 2000))"},
			}
			return &ai.ModelResponse{Message: ai.NewModelMessage(ai.NewToolRequestPart(request))}, nil
		})

	answer, err := genkit.Generate(ctx, g,
		ai.WithModel(scripted), ai.WithPrompt("question"), ai.WithTools(tool))
	if err != nil {
		t.Fatalf("the generation failed: %v", err)
	}
	if answer.Text() != "done" || calls != 2 {
		t.Errorf("answer = %q, model calls = %d", answer.Text(), calls)
	}
	if output == nil {
		t.Fatal("the model got no tool output")
	}
	if output["stop"] != "finished" || output["value"] != "300" || output["tool_calls"] != float64(2) {
		t.Errorf("the tool returned to the model: %v", output)
	}
}
