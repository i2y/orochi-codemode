package connectgo

import (
	"context"
	"strings"
	"testing"

	"github.com/i2y/orochi"
)

func TestCallLine(t *testing.T) {
	desk, err := OpenAPI(context.Background(), API{Name: "desk", Location: "testdata/helpdesk.yaml", Server: "https://desk.example"})
	if err != nil {
		t.Fatal(err)
	}
	greet := orochi.Tool{Name: "greet", Params: []string{"name", "loud"}, Call: func(context.Context, string) (string, error) { return `"hi"`, nil }}
	opts := std(greet)
	opts.ToolModule = "shop"
	cs := connectMCP(t, Config{Files: files(t), ExecOptions: opts}, Server(ordersServer(newShop())), desk)
	for query, want := range map[string]string{
		// The fields of the request, and the keys of the response.
		"ListOrders": `shop.call("/orders.v1.OrderService/ListOrders", customer: str = ..., status: Status = ...) -> {orders}`,
		"GetTotals":  `shop.call("/orders.v1.OrderService/GetTotals") -> {by_customer, biggest, ids, count, totals}`,
		"WatchOrders": `shop.call("/orders.v1.OrderService/WatchOrders", customer: str = ..., limit: int | None = None) -> ` +
			`list[{id, customer, total, status, created, items}]`,
		// The parameters with their defaults, one that is no name of
		// Python among them.
		"listTickets": `shop.call("desk.listTickets", status: desk_Status = ..., tag: list[str] = ..., limit: int = 20) -> ` +
			`list[{id, title, status, assignee, customer, opened, tags}]`,
		"getTicket":  `shop.call("desk.getTicket", id: int, "X-Request-ID": str = ...) -> {id, title, status, assignee, customer, opened, tags}`,
		"openTicket": `shop.call("desk.openTicket", body: NewTicket) -> {id, title, status, assignee, customer, opened, tags}`,
		"greet":      `shop.greet(name, loud)`,
	} {
		if got := value(t, cs, SearchTool, `h = shop.search("`+query+`")[0]; print(h["call"]) or len(h)`); got != "3" {
			t.Errorf("%s: %s keys", query, got)
		}
		r, _ := runTool(t, cs, SearchTool, `print(h["call"])`)
		if got := strings.TrimSpace(r.Stdout); got != want {
			t.Errorf("%s:\n%s, want\n%s", query, got, want)
		}
	}
	// Only the best hits have one, and none does when nothing is looked for.
	for code, want := range map[string]string{
		`["call" in h for h in shop.search("orders")]`: "[True, True, True, False, False]",
		`any("call" in h for h in shop.search())`:      "False",
	} {
		if got := value(t, cs, SearchTool, code); got != want {
			t.Errorf("%s: %s, want %s", code, got, want)
		}
	}
}

func TestShape(t *testing.T) {
	if got := shape(nil); got != "{}" {
		t.Error(got)
	}
	keys := strings.Fields(strings.Repeat("abcdefgh ", 50)) // 10 bytes each with their commas
	got := shape(keys)
	if want := "{" + strings.Repeat("abcdefgh, ", shapeMax/10) + "...}"; got != want {
		t.Errorf("%s, want %s", got, want)
	}
	if keys[shapeMax/10] != "abcdefgh" {
		t.Error("shape changed its keys")
	}
}
