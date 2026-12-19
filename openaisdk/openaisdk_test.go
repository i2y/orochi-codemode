package openaisdk_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/i2y/orochi"
	"github.com/i2y/orochi/stdlib"
	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/responses"

	codemode "github.com/i2y/orochi-codemode"
	"github.com/i2y/orochi-codemode/openaisdk"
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

func functionCall(t *testing.T, name, callID, arguments string) responses.ResponseFunctionToolCall {
	t.Helper()
	wire, err := json.Marshal(map[string]string{
		"type": "function_call", "call_id": callID, "name": name, "arguments": arguments,
	})
	if err != nil {
		t.Fatal(err)
	}
	var call responses.ResponseFunctionToolCall
	if err := json.Unmarshal(wire, &call); err != nil {
		t.Fatal(err)
	}
	return call
}

func outputText(t *testing.T, item responses.ResponseInputItemUnionParam, callID string) string {
	t.Helper()
	o := item.OfFunctionCallOutput
	if o == nil || o.CallID.Value != callID || !o.Output.OfString.Valid() {
		t.Fatalf("not a function_call_output with a string for %s: %+v", callID, item)
	}
	return o.Output.OfString.Value
}

// call calls tool as a function-calling loop does when the model asks for it.
func call(t *testing.T, tool *openaisdk.CodeTool, code string) result {
	t.Helper()
	args, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		t.Fatal(err)
	}
	item, err := tool.Run(t.Context(), functionCall(t, codemode.Name, "call_01", string(args)))
	if err != nil {
		t.Fatalf("a Go error, not a result: %v", err)
	}
	text := outputText(t, item, "call_01")
	var res result
	if err := json.Unmarshal([]byte(text), &res); err != nil {
		t.Fatalf("the result is not JSON: %v\n%s", err, text)
	}
	return res
}

func TestNewTool(t *testing.T) {
	e := executor(t)
	tool := openaisdk.NewTool(e, codemode.Options{Description: codemode.Describe("", []orochi.Tool{lookupOrder})})
	b, err := json.Marshal(tool.Param())
	if err != nil {
		t.Fatal(err)
	}
	var def struct {
		Type        string `json:"type"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Parameters  struct {
			Type       string         `json:"type"`
			Required   []string       `json:"required"`
			Properties map[string]any `json:"properties"`
		} `json:"parameters"`
	}
	if err := json.Unmarshal(b, &def); err != nil {
		t.Fatal(err)
	}
	if def.Type != "function" || def.Name != codemode.Name || def.Parameters.Type != "object" ||
		len(def.Parameters.Required) != 1 || !strings.Contains(def.Description, "lookup_order(order_id)") {
		t.Errorf("unexpected definition: %s", b)
	}
	if r := call(t, tool, "from tools import lookup_order\nsum(lookup_order(i)['total'] for i in (1000, 2000))"); r.Value != "300" || r.ToolCalls != 2 {
		t.Errorf("a program that calls the Go function: %+v", r)
	}

	plain := openaisdk.NewTool(e, codemode.Options{Name: "python"})
	param := plain.Param().OfFunction
	if param == nil || param.Name != "python" || param.Description.Value != codemode.Describe("", nil) {
		t.Errorf("the defaults: %+v", plain.Param())
	}
}

func TestRunErrorOutputs(t *testing.T) {
	e := executor(t)
	tool := openaisdk.NewTool(e, codemode.Options{})

	item, err := tool.Run(t.Context(), functionCall(t, "other", "call_other", `{"code":"1"}`))
	if err != nil || !strings.Contains(outputText(t, item, "call_other"), "unknown function") {
		t.Errorf("a call of another tool: %+v, %v", item, err)
	}

	item, err = tool.Run(t.Context(), functionCall(t, codemode.Name, "call_bad", `{"code":1}`))
	if err != nil || !strings.Contains(outputText(t, item, "call_bad"), `no string "code"`) {
		t.Errorf("arguments without a string code: %+v, %v", item, err)
	}

	r := call(t, tool, "raise ValueError('no')")
	if r.Exception == nil || r.Exception.Type != "ValueError" {
		t.Errorf("a program that raises: %+v", r)
	}
}

func TestResponsesRoundTrip(t *testing.T) {
	e := executor(t)
	tool := openaisdk.NewTool(e, codemode.Options{Description: codemode.Describe("", []orochi.Tool{lookupOrder})})
	code := "from tools import lookup_order\nsum(lookup_order(i)['total'] for i in (1000, 2000))"
	args, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		t.Fatal(err)
	}

	var requests []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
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
		var output any
		if len(requests) == 1 {
			output = []any{map[string]any{
				"id": "fc_1", "type": "function_call", "status": "completed",
				"call_id": "call_01", "name": "run_python", "arguments": string(args),
			}}
		} else {
			output = []any{map[string]any{
				"id": "msg_1", "type": "message", "status": "completed", "role": "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": "done", "annotations": []any{}}},
			}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": fmt.Sprintf("resp_%d", len(requests)), "object": "response", "created_at": 0,
			"model": "test-model", "status": "completed", "output": output,
			"parallel_tool_calls": true, "temperature": 1, "top_p": 1,
			"tool_choice": "auto", "tools": []any{},
		})
	}))
	defer server.Close()

	client := openai.NewClient(
		option.WithUnsafeAllowHTTP(),
		option.WithBaseURL(server.URL+"/v1"),
		option.WithAPIKey("test"),
		option.WithMaxRetries(0),
	)
	params := responses.ResponseNewParams{
		Model: openai.ChatModelGPT6_2Sol,
		Tools: []responses.ToolUnionParam{tool.Param()},
		Input: responses.ResponseNewParamsInputUnion{OfString: openai.String("question")},
	}
	first, err := client.Responses.New(t.Context(), params)
	if err != nil {
		t.Fatalf("the first response: %v", err)
	}
	var outputs []responses.ResponseInputItemUnionParam
	for _, item := range first.Output {
		if item.Type != "function_call" {
			continue
		}
		out, err := tool.Run(t.Context(), item.AsFunctionCall())
		if err != nil {
			t.Fatal(err)
		}
		outputs = append(outputs, out)
	}
	if len(outputs) != 1 {
		t.Fatalf("the first response had %d function calls", len(outputs))
	}
	params.PreviousResponseID = openai.String(first.ID)
	params.Input = responses.ResponseNewParamsInputUnion{OfInputItemList: outputs}

	second, err := client.Responses.New(t.Context(), params)
	if err != nil {
		t.Fatalf("the second response: %v", err)
	}
	if second.OutputText() != "done" {
		t.Fatalf("the second response text = %q", second.OutputText())
	}
	if len(requests) != 2 {
		t.Fatalf("the server got %d requests", len(requests))
	}

	input, ok := requests[1]["input"].([]any)
	if !ok || len(input) != 1 {
		t.Fatalf("the second request's input: %v", requests[1]["input"])
	}
	item, _ := input[0].(map[string]any)
	if item["type"] != "function_call_output" || item["call_id"] != "call_01" {
		t.Fatalf("not a function_call_output for call_01: %v", item)
	}
	text, _ := item["output"].(string)
	var res result
	if err := json.Unmarshal([]byte(text), &res); err != nil {
		t.Fatalf("the function output is not a Result in JSON: %v\n%s", err, text)
	}
	if res.Value != "300" || res.ToolCalls != 2 {
		t.Errorf("the second request carried %+v", res)
	}
}
