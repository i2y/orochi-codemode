package connectgo

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/i2y/orochi"
	"github.com/i2y/orochi/stdlib"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestMain lets the test binary be the child process of an Executor.
func TestMain(m *testing.M) {
	orochi.ChildMain(stdlib.FS)
	os.Exit(m.Run())
}

func TestImported(t *testing.T) {
	const total = `sum(o["total"] for o in %.call("/orders.v1.OrderService/ListOrders", customer="cid")["orders"])`
	for _, module := range []string{"", "shop"} {
		opts := std()
		opts.ToolModule = module
		cs := connectMCP(t, Config{ExecOptions: opts}, Server(ordersServer(newShop())))
		if module == "" {
			module = DefaultModule
		}
		if got := value(t, cs, SearchTool, module+`.search("cancel")[0]["name"]`); got != "'/orders.v1.OrderService/CancelOrder'" {
			t.Errorf("search with %s: %s", module, got)
		}
		if got := value(t, cs, ExecuteTool, strings.Replace(total, "%", module, 1)); got != "300" {
			t.Errorf("execute with %s: %s", module, got)
		}
		// A name that a program defines stays, that of the module too.
		value(t, cs, ExecuteTool, module+" = 1")
		if got := value(t, cs, ExecuteTool, module); got != "1" {
			t.Errorf("%s after a program changed it: %s", module, got)
		}

		res, err := cs.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range res.Tools {
			if !strings.Contains(tool.Description, "the module "+module+", which is imported already") {
				t.Errorf("the description of %s does not say that %s is imported:\n%s", tool.Name, module, tool.Description)
			}
		}
	}
}

// The handler has a Python session for each program when there is no MCP
// session.
func TestImportedWithoutSession(t *testing.T) {
	h, err := newHandler(Config{ExecOptions: std()}, []Source{Server(ordersServer(newShop()))})
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.tool(true)(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{
		Name: SearchTool, Arguments: []byte(`{"code": "len(api.search('cancel'))"}`)}})
	if err != nil {
		t.Fatal(err)
	}
	if text := res.Content[0].(*mcp.TextContent).Text; res.IsError || !strings.Contains(text, `"value":"1"`) {
		t.Errorf("error %v: %s", res.IsError, text)
	}
}

func TestImportedAfterLostSession(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cs := connectMCP(t, Config{ExecOptions: orochi.ExecOptions{
		Backend: orochi.ChildProcess, Command: []string{exe}, NoSandbox: true,
	}}, Server(ordersServer(newShop())))
	const count = `len(api.call("/orders.v1.OrderService/ListOrders", customer="ann")["orders"])`
	if got := value(t, cs, ExecuteTool, count); got != "2" {
		t.Errorf("before: %s", got)
	}
	if r, isError := runTool(t, cs, ExecuteTool, "import os\nx = 1\nos._exit(3)"); r.Stop != "crash" || !isError {
		t.Fatalf("stop %s, error %v", r.Stop, isError)
	}
	if got := value(t, cs, ExecuteTool, count+", 'x' in globals()"); got != "(2, False)" {
		t.Errorf("after: %s", got)
	}
}
