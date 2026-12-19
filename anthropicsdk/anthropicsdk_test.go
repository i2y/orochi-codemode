package anthropicsdk_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	anthropic "github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/anthropics/anthropic-sdk-go/toolrunner"
	"github.com/i2y/orochi"
	"github.com/i2y/orochi/stdlib"

	codemode "github.com/i2y/orochi-codemode"
	"github.com/i2y/orochi-codemode/anthropicsdk"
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

func toolUse(t *testing.T, name, id string, input any) anthropic.ToolUseBlock {
	t.Helper()
	b, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	wire := `{"type":"tool_use","id":` + fmt.Sprintf("%q", id) + `,"name":` + fmt.Sprintf("%q", name) + `,"input":` + string(b) + `}`
	var use anthropic.ToolUseBlock
	if err := json.Unmarshal([]byte(wire), &use); err != nil {
		t.Fatal(err)
	}
	return use
}

// call calls tool as a tool-use loop does when the model asks for it.
func call(t *testing.T, tool *anthropicsdk.CodeTool, code string) (result, bool) {
	t.Helper()
	use := toolUse(t, codemode.Name, "toolu_01", map[string]string{"code": code})
	block, err := tool.Run(t.Context(), use)
	if err != nil {
		t.Fatalf("a Go error, not a result: %v", err)
	}
	r := block.OfToolResult
	if r == nil || r.ToolUseID != "toolu_01" || len(r.Content) != 1 || r.Content[0].OfText == nil {
		t.Fatalf("not a tool_result with one text block for toolu_01: %+v", block)
	}
	var res result
	if err := json.Unmarshal([]byte(r.Content[0].OfText.Text), &res); err != nil {
		t.Fatalf("the result is not JSON: %v", err)
	}
	return res, r.IsError.Value
}

func TestNewTool(t *testing.T) {
	e := executor(t)
	tool := anthropicsdk.NewTool(e, codemode.Options{Description: codemode.Describe("", []orochi.Tool{lookupOrder})})
	if tool.Name() != codemode.Name || !strings.Contains(tool.Description(), "\nlookup_order(order_id) returns") {
		t.Errorf("Name = %q, Description =\n%s", tool.Name(), tool.Description())
	}
	b, err := json.Marshal(tool.Param())
	if err != nil {
		t.Fatal(err)
	}
	var def struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		InputSchema struct {
			Type       string         `json:"type"`
			Required   []string       `json:"required"`
			Properties map[string]any `json:"properties"`
		} `json:"input_schema"`
	}
	if err := json.Unmarshal(b, &def); err != nil {
		t.Fatal(err)
	}
	if def.Name != codemode.Name || def.InputSchema.Type != "object" || len(def.InputSchema.Required) != 1 ||
		!strings.Contains(def.Description, "lookup_order(order_id)") {
		t.Errorf("unexpected definition: %s", b)
	}
	code := "from tools import lookup_order\nsum(lookup_order(i)['total'] for i in (1000, 2000))"
	if r, isError := call(t, tool, code); r.Value != "300" || r.ToolCalls != 2 || isError {
		t.Errorf("a program that calls the Go function: %+v (is_error %v)", r, isError)
	}

	input, _ := json.Marshal(map[string]string{"code": "1 + 1"})
	blocks, err := tool.Execute(t.Context(), input)
	if err != nil || len(blocks) != 1 || blocks[0].OfText == nil || !strings.Contains(blocks[0].OfText.Text, `"value":"2"`) {
		t.Errorf("Execute as a BetaTool: blocks = %+v, err = %v", blocks, err)
	}

	plain := anthropicsdk.NewTool(e, codemode.Options{Name: "python"})
	if plain.Name() != "python" || plain.Description() != codemode.Describe("", nil) {
		t.Errorf("the defaults: Name = %q, Description =\n%s", plain.Name(), plain.Description())
	}
}

func TestRunErrorResults(t *testing.T) {
	e := executor(t)
	tool := anthropicsdk.NewTool(e, codemode.Options{})

	other := toolUse(t, "other", "toolu_other", map[string]string{"code": "1"})
	block, err := tool.Run(t.Context(), other)
	if err != nil || block.OfToolResult == nil || !block.OfToolResult.IsError.Value {
		t.Errorf("a block for another tool: %+v, %v", block, err)
	}

	bad := toolUse(t, codemode.Name, "toolu_bad", map[string]int{"code": 1})
	block, err = tool.Run(t.Context(), bad)
	if err != nil || block.OfToolResult == nil || !block.OfToolResult.IsError.Value {
		t.Errorf("input without a string code: %+v, %v", block, err)
	}

	res, isError := call(t, tool, "raise ValueError('no')")
	if res.Exception == nil || !isError {
		t.Errorf("a program that does not finish: %+v (is_error %v)", res, isError)
	}
}

type orderID struct {
	ID int `json:"id"`
}

type order struct {
	ID     int    `json:"id"`
	Total  int    `json:"total"`
	Status string `json:"status"`
}

func betaText(text string) anthropic.BetaToolResultBlockParamContentUnion {
	return anthropic.BetaToolResultBlockParamContentUnion{OfText: &anthropic.BetaTextBlockParam{Text: text}}
}

func schema(properties map[string]any, required ...string) anthropic.BetaToolInputSchemaParam {
	return anthropic.BetaToolInputSchemaParam{Properties: properties, Required: required}
}

func TestCodeMode(t *testing.T) {
	getOrder := toolrunner.NewBetaTool("get_order", "Returns an order.",
		schema(map[string]any{"id": map[string]any{"type": "integer", "description": "The number of the order."}}, "id"),
		func(_ context.Context, in orderID) (anthropic.BetaToolResultBlockParamContentUnion, error) {
			var out order
			switch in.ID {
			case 1, 3:
				out = order{ID: in.ID, Total: 100 * in.ID, Status: "open"}
			case 2:
				out = order{ID: 2, Total: 200, Status: "shipped"}
			default:
				return betaText(""), fmt.Errorf("no order %d", in.ID)
			}
			b, err := json.Marshal(out)
			return betaText(string(b)), err
		})
	type person struct {
		Name string `json:"name"`
	}
	greet := toolrunner.NewBetaTool("greet", "Greets a person.",
		schema(map[string]any{"name": map[string]any{"type": "string"}}, "name"),
		func(_ context.Context, in person) (anthropic.BetaToolResultBlockParamContentUnion, error) {
			return betaText("Hello, " + in.Name), nil
		})

	tool, s, err := anthropicsdk.CodeMode([]anthropic.BetaTool{getOrder, greet}, codemode.Config{
		ExecOptions: orochi.ExecOptions{Stdlib: stdlib.FS},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, want := range []string{"\nget_order(id: int)\n    Returns an order.\n    id: The number of the order.\n", "\ngreet(name: str)\n"} {
		if !strings.Contains(tool.Description(), want) {
			t.Errorf("Description has no %q:\n%s", want, tool.Description())
		}
	}
	if r, _ := call(t, tool, "import tools\nsum(o['total'] for o in map(tools.get_order, (1, 2, 3)) if o['status'] == 'open')"); r.Value != "400" || r.ToolCalls != 3 {
		t.Errorf("a program that calls a tool three times: %+v", r)
	}
	if r, _ := call(t, tool, "import tools\ntools.greet('Aiko')"); r.Value != "'Hello, Aiko'" {
		t.Errorf("a tool that returns a string: %+v", r)
	}
	r, _ := call(t, tool, "import tools\ntools.get_order(9)")
	if r.Exception == nil || r.Exception.Type != "tools.ToolError" || !strings.Contains(r.Exception.Message, "no order 9") {
		t.Errorf("a tool that fails: %+v", r)
	}
}

func TestMessagesRoundTrip(t *testing.T) {
	e := executor(t)
	tool := anthropicsdk.NewTool(e, codemode.Options{Description: codemode.Describe("", []orochi.Tool{lookupOrder})})
	code := "from tools import lookup_order\nsum(lookup_order(i)['total'] for i in (1000, 2000))"

	var requests []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		requests = append(requests, body)
		w.Header().Set("Content-Type", "application/json")
		usage := map[string]any{"input_tokens": 1, "output_tokens": 1}
		var content any
		stopReason := "end_turn"
		if len(requests) == 1 {
			content = []any{map[string]any{
				"type": "tool_use", "id": "toolu_01", "name": "run_python",
				"input": map[string]any{"code": code},
			}}
			stopReason = "tool_use"
		} else {
			content = []any{map[string]any{"type": "text", "text": "done"}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": fmt.Sprintf("msg_%d", len(requests)), "type": "message", "role": "assistant",
			"model": "claude-test", "content": content, "stop_reason": stopReason,
			"stop_sequence": nil, "usage": usage,
		})
	}))
	defer server.Close()

	client := anthropic.NewClient(option.WithBaseURL(server.URL), option.WithAPIKey("test"))
	messages := []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock("question"))}
	first, err := client.Messages.New(t.Context(), anthropic.MessageNewParams{
		Model: anthropic.ModelClaudeSonnet4_5, MaxTokens: 1024,
		Tools: []anthropic.ToolUnionParam{tool.Param()}, Messages: messages,
	})
	if err != nil {
		t.Fatalf("the first response: %v", err)
	}
	if first.StopReason != anthropic.StopReasonToolUse {
		t.Fatalf("the first response did not ask for the tool: %+v", first)
	}
	messages = append(messages, first.ToParam())
	var results []anthropic.ContentBlockParamUnion
	for _, block := range first.Content {
		use, ok := block.AsAny().(anthropic.ToolUseBlock)
		if !ok {
			continue
		}
		result, err := tool.Run(t.Context(), use)
		if err != nil {
			t.Fatal(err)
		}
		results = append(results, result)
	}
	if len(results) != 1 {
		t.Fatalf("the first response had %d tool uses", len(results))
	}
	messages = append(messages, anthropic.NewUserMessage(results...))

	second, err := client.Messages.New(t.Context(), anthropic.MessageNewParams{
		Model: anthropic.ModelClaudeSonnet4_5, MaxTokens: 1024,
		Tools: []anthropic.ToolUnionParam{tool.Param()}, Messages: messages,
	})
	if err != nil {
		t.Fatalf("the second response: %v", err)
	}
	if second.StopReason != anthropic.StopReasonEndTurn || len(second.Content) == 0 {
		t.Fatalf("the second response did not end: %+v", second)
	}
	if len(requests) != 2 {
		t.Fatalf("the server got %d requests", len(requests))
	}

	msgs, ok := requests[1]["messages"].([]any)
	if !ok || len(msgs) != 3 {
		t.Fatalf("the second request's messages: %v", requests[1]["messages"])
	}
	last, _ := msgs[2].(map[string]any)
	content, _ := last["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("the tool result content: %v", last["content"])
	}
	block, _ := content[0].(map[string]any)
	if block["type"] != "tool_result" || block["tool_use_id"] != "toolu_01" {
		t.Fatalf("not a tool_result for toolu_01: %v", block)
	}
	parts, _ := block["content"].([]any)
	if len(parts) != 1 {
		t.Fatalf("the tool_result parts: %v", block["content"])
	}
	part, _ := parts[0].(map[string]any)
	text, _ := part["text"].(string)
	var res result
	if err := json.Unmarshal([]byte(text), &res); err != nil {
		t.Fatalf("the tool result is not a Result in JSON: %v\n%s", err, text)
	}
	if res.Value != "300" || res.ToolCalls != 2 {
		t.Errorf("the second request carried %+v", res)
	}
}
