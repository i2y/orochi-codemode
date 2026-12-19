package agentframework_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/i2y/orochi"
	"github.com/i2y/orochi/stdlib"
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

	ft, s, err := agentframework.CodeMode([]tool.Tool{getOrder, greet}, codemode.Config{
		ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, want := range []string{"\nget_order(id: int)\n    Returns an order.\n    id: The number of the order.\n", "\ngreet(name: str)\n"} {
		if !strings.Contains(ft.Description(), want) {
			t.Errorf("Description has no %q:\n%s", want, ft.Description())
		}
	}
	if r := call(t, ft, "import tools\nsum(o['total'] for o in map(tools.get_order, (1, 2, 3)) if o['status'] == 'open')"); r.Value != "400" || r.ToolCalls != 3 {
		t.Errorf("a program that calls a tool three times: %+v", r)
	}
	if r := call(t, ft, "import tools\ntools.greet('Aiko')"); r.Value != "'Hello, Aiko'" {
		t.Errorf("a tool that returns a string: %+v", r)
	}
	r := call(t, ft, "import tools\ntools.get_order(9)")
	if r.Exception == nil || r.Exception.Type != "tools.ToolError" || !strings.Contains(r.Exception.Message, "no order 9") {
		t.Errorf("a tool that fails: %+v", r)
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
		if _, _, err := agentframework.CodeMode([]tool.Tool{refused}, codemode.Config{}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
