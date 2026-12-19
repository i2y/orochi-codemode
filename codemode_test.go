package codemode_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/i2y/orochi"
	"github.com/i2y/orochi/stdlib"

	codemode "github.com/i2y/orochi-codemode"
)

// result is the part of orochi's Result that the tests read.
type result struct {
	Stop      string `json:"stop"`
	Stdout    string `json:"stdout"`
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
		t.Fatalf("the answer is not a Result in JSON: %v\n%s", err, text)
	}
	return r
}

func run(t *testing.T, s *codemode.Session, code string) result {
	t.Helper()
	out, err := s.Run(t.Context(), code)
	if err != nil {
		t.Fatalf("Run(%q): %v", code, err)
	}
	return parse(t, out)
}

func nop(context.Context, string) (string, error) { return "", nil }

func TestToolSignature(t *testing.T) {
	params := json.RawMessage(`{"type":"object","properties":{
		"city":{"type":"string","description":"The name of the city."},
		"unit":{"type":"string","enum":["c","f"]},
		"days":{"type":"integer"},
		"from":{"type":"string"},
		"user-id":{"type":"integer"}},
		"required":["days","city","user-id"]}`)
	tool, err := codemode.Tool("get-weather", "Returns the weather.", params, nop)
	if err != nil {
		t.Fatal(err)
	}
	if tool.Name != "get_weather" {
		t.Errorf("Name = %q, want get_weather", tool.Name)
	}
	if want := []string{"city", "days", "unit"}; !slices.Equal(tool.Params, want) {
		t.Errorf("Params = %q, want %q", tool.Params, want)
	}
	want := `get_weather(city: str, days: int, unit: Literal["c", "f"] = ...)
    Returns the weather.
    city: The name of the city.
    Pass "from" (str, optional) as **{"from": ...}.
    Pass "user-id" (int, required) as **{"user-id": ...}.`
	if tool.Description != want {
		t.Errorf("Description =\n%s\nwant\n%s", tool.Description, want)
	}
}

func TestToolNames(t *testing.T) {
	for name, want := range map[string]string{
		"lookup_order": "lookup_order", "get.order": "get_order", "class": "class_",
		"1st": "_1st", "ToolError": "ToolError_",
	} {
		tool, err := codemode.Tool(name, "", nil, nop)
		if err != nil {
			t.Fatal(err)
		}
		if tool.Name != want {
			t.Errorf("Tool(%q).Name = %q, want %q", name, tool.Name, want)
		}
	}
	if _, err := codemode.Tool("x", "", nil, nil); err == nil {
		t.Error("Tool without a call: no error")
	}
	if _, err := codemode.Tool("x", "", json.RawMessage(`{"properties": 1}`), nop); err == nil {
		t.Error("Tool with a broken schema: no error")
	}
}

func TestDescribe(t *testing.T) {
	if d := codemode.Describe("", nil); strings.Contains(d, "Functions:") || !strings.Contains(d, "Python 3.14") {
		t.Errorf("Describe without tools:\n%s", d)
	}
	d := codemode.Describe("shop", []orochi.Tool{
		{Name: "lookup_order", Description: "lookup_order(order_id) returns a dict.", Params: []string{"order_id"}},
		{Name: "cancel", Description: "Cancels an order.", Params: []string{"order_id", "reason"}},
		{Name: "ping"},
	})
	for _, want := range []string{
		`"import shop"`, "shop.ToolError", "\nlookup_order(order_id) returns a dict.\n",
		"\ncancel(order_id, reason)\n    Cancels an order.\n", "\nping()\n",
	} {
		if !strings.Contains(d, want) {
			t.Errorf("Describe has no %q:\n%s", want, d)
		}
	}
}

func TestCode(t *testing.T) {
	if code, err := codemode.Code(`{"code": "1 + 1"}`); err != nil || code != "1 + 1" {
		t.Errorf("Code = %q, %v", code, err)
	}
	if _, err := codemode.Code(`print(1)`); err == nil {
		t.Error("Code of a bare program: no error")
	}
}

func TestRun(t *testing.T) {
	e, err := orochi.NewExecutor(orochi.ExecOptions{Stdlib: stdlib.FS})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	out, err := codemode.Run(t.Context(), e, "print('hi')\n'<b>' * 2")
	if err != nil {
		t.Fatal(err)
	}
	r := parse(t, out)
	if r.Stop != "finished" || r.Stdout != "hi\n" || r.Value != "'<b><b>'" {
		t.Errorf("Run = %+v", r)
	}
	if !strings.Contains(out, "<b>") {
		t.Errorf("Run escaped < and >: %s", out)
	}
}

func TestSession(t *testing.T) {
	lookup, err := codemode.Tool("lookup_order", "Returns an order.",
		json.RawMessage(`{"type":"object","properties":{"order_id":{"type":"integer"}},"required":["order_id"]}`),
		func(_ context.Context, args string) (string, error) {
			var in struct {
				OrderID int `json:"order_id"`
			}
			if err := json.Unmarshal([]byte(args), &in); err != nil {
				return "", err
			}
			switch in.OrderID {
			case 1:
				return `{"id": 1, "total": 1200}`, nil
			case 2:
				panic("broken")
			}
			return "", fmt.Errorf("no order %d", in.OrderID)
		})
	if err != nil {
		t.Fatal(err)
	}
	s, err := codemode.NewSession(orochi.ExecOptions{Stdlib: stdlib.FS, Tools: []orochi.Tool{lookup}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if d := s.Describe(); !strings.Contains(d, "\nlookup_order(order_id: int)\n    Returns an order.\n") {
		t.Errorf("Describe:\n%s", d)
	}

	if r := run(t, s, "import tools\norder = tools.lookup_order(1)\norder['total']"); r.Value != "1200" || r.ToolCalls != 1 {
		t.Errorf("a call: %+v", r)
	}
	if r := run(t, s, "order['id']"); r.Value != "1" {
		t.Errorf("the names of the last program: %+v", r)
	}
	r := run(t, s, "import tools\ntools.lookup_order(3)")
	if r.Exception == nil || r.Exception.Type != "tools.ToolError" || !strings.Contains(r.Exception.Message, "no order 3") {
		t.Errorf("a call that fails: %+v", r)
	}
	r = run(t, s, "import tools\ntools.lookup_order(order_id=2)")
	if r.Exception == nil || r.Exception.Type != "tools.ToolError" || !strings.Contains(r.Exception.Message, "panicked") {
		t.Errorf("a call that panics: %+v", r)
	}
}

func TestSessionContextEnds(t *testing.T) {
	s, err := codemode.NewSession(orochi.ExecOptions{Stdlib: stdlib.FS})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, err := s.Run(ctx, "while True:\n    pass"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Run past the deadline of its context: %v, want %v", err, context.DeadlineExceeded)
	}
}

func TestSessionClose(t *testing.T) {
	s, err := codemode.NewSession(orochi.ExecOptions{Stdlib: stdlib.FS})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close of a session that ran nothing: %v", err)
	}
	if _, err := s.Run(t.Context(), "1"); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Errorf("Run after Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Errorf("a second Close: %v", err)
	}
}

func TestNewSessionChecksTools(t *testing.T) {
	one, _ := codemode.Tool("lookup-order", "", nil, nop)
	other, _ := codemode.Tool("lookup_order", "", nil, nop)
	if _, err := codemode.NewSession(orochi.ExecOptions{Tools: []orochi.Tool{one, other}}); err == nil || !strings.Contains(err.Error(), "lookup_order") {
		t.Errorf("two tools of one Python name: %v", err)
	}
	if _, err := codemode.NewSession(orochi.ExecOptions{Tools: []orochi.Tool{{Name: "x"}}}); err == nil {
		t.Error("a tool without a Call: no error")
	}
}
