package langchaingo_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/i2y/orochi"
	"github.com/i2y/orochi/stdlib"
	"github.com/tmc/langchaingo/agents"
	"github.com/tmc/langchaingo/llms/fake"
	"github.com/tmc/langchaingo/schema"
	"github.com/tmc/langchaingo/tools"

	codemode "github.com/i2y/orochi-codemode"
	"github.com/i2y/orochi-codemode/langchaingo"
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

// decode decodes the Result that goes back to the model.
func decode(t *testing.T, out string) result {
	t.Helper()
	var r result
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("the result is not JSON: %v\n%s", err, out)
	}
	return r
}

// call calls tool as the agents' executor does.
func call(t *testing.T, tool tools.Tool, input string) result {
	t.Helper()
	out, err := tool.Call(t.Context(), input)
	if err != nil {
		t.Fatalf("the tool returned an error, which would end the agent's run: %v", err)
	}
	return decode(t, out)
}

func TestNewTool(t *testing.T) {
	e := executor(t)
	tool := langchaingo.NewTool(e, codemode.Options{Description: codemode.Describe("", []orochi.Tool{lookupOrder})})
	if tool.Name() != codemode.Name || !strings.Contains(tool.Description(), "\nlookup_order(order_id) returns") {
		t.Errorf("Name = %q, Description =\n%s", tool.Name(), tool.Description())
	}
	code := "from tools import lookup_order\nsum(lookup_order(i)['total'] for i in (1000, 2000))"
	if r := call(t, tool, code); r.Value != "300" || r.ToolCalls != 2 {
		t.Errorf("the program as the input: %+v", r)
	}
	args, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		t.Fatal(err)
	}
	if r := call(t, tool, string(args)); r.Value != "300" || r.ToolCalls != 2 {
		t.Errorf("the program in a JSON object: %+v", r)
	}

	plain := langchaingo.NewTool(e, codemode.Options{Name: "python"})
	if plain.Name() != "python" || plain.Description() != codemode.Describe("", nil) {
		t.Errorf("the defaults: Name = %q, Description =\n%s", plain.Name(), plain.Description())
	}
}

// functionTool is a tool of LangChainGo backed by a Go function.
type functionTool struct {
	name        string
	description string
	call        func(context.Context, string) (string, error)
}

func (t functionTool) Name() string        { return t.name }
func (t functionTool) Description() string { return t.description }
func (t functionTool) Call(ctx context.Context, input string) (string, error) {
	return t.call(ctx, input)
}

func TestCodeMode(t *testing.T) {
	getOrder := functionTool{
		name: "get_order", description: "Returns an order.",
		call: func(_ context.Context, input string) (string, error) {
			id, err := strconv.Atoi(input)
			if err != nil {
				return "", err
			}
			switch id {
			case 1, 3:
				return fmt.Sprintf(`{"id":%d,"total":%d,"status":"open"}`, id, 100*id), nil
			case 2:
				return `{"id":2,"total":200,"status":"shipped"}`, nil
			}
			return "", fmt.Errorf("no order %d", id)
		},
	}
	greet := functionTool{
		name: "greet", description: "Greets a person.",
		call: func(_ context.Context, input string) (string, error) { return "Hello, " + input, nil },
	}

	tool, s, err := langchaingo.CodeMode([]tools.Tool{getOrder, greet}, codemode.Config{
		ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, want := range []string{"\nget_order(input: str)\n    Returns an order.\n    input: The input of the tool.\n", "\ngreet(input: str)\n"} {
		if !strings.Contains(tool.Description(), want) {
			t.Errorf("Description has no %q:\n%s", want, tool.Description())
		}
	}
	if r := call(t, tool, "import tools\nsum(o['total'] for o in map(tools.get_order, ('1', '2', '3')) if o['status'] == 'open')"); r.Value != "400" || r.ToolCalls != 3 {
		t.Errorf("a program that calls a tool three times: %+v", r)
	}
	if r := call(t, tool, "import tools\ntools.greet('Aiko')"); r.Value != "'Hello, Aiko'" {
		t.Errorf("a tool that returns a string: %+v", r)
	}
	r := call(t, tool, "import tools\ntools.get_order('9')")
	if r.Exception == nil || r.Exception.Type != "tools.ToolError" || !strings.Contains(r.Exception.Message, "no order 9") {
		t.Errorf("a tool that fails: %+v", r)
	}
}

func TestAgentLoop(t *testing.T) {
	e := executor(t)
	tool := langchaingo.NewTool(e, codemode.Options{Description: codemode.Describe("", []orochi.Tool{lookupOrder})})
	code := "from tools import lookup_order\nsum(lookup_order(i)['total'] for i in (1000, 2000))"
	args, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		t.Fatal(err)
	}
	llm := fake.NewFakeLLM([]string{
		"Thought: I should calculate it with Python.\nAction: run_python\nAction Input: " + string(args),
		"Thought: I now know the final answer\nFinal Answer: 300",
	})
	agent := agents.NewOneShotAgent(llm, []tools.Tool{tool})
	executor := agents.NewExecutor(agent, agents.WithReturnIntermediateSteps())

	out, err := executor.Call(t.Context(), map[string]any{"input": "What is the total?"})
	if err != nil {
		t.Fatalf("the agent failed: %v", err)
	}
	if out["output"] != "300" {
		t.Errorf("output = %v", out["output"])
	}
	steps, ok := out["intermediateSteps"].([]schema.AgentStep)
	if !ok || len(steps) != 1 {
		t.Fatalf("intermediateSteps = %#v", out["intermediateSteps"])
	}
	r := decode(t, steps[0].Observation)
	if r.Value != "300" || r.ToolCalls != 2 {
		t.Errorf("the observation: %+v", r)
	}
}
