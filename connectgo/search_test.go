package connectgo

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/i2y/orochi"
)

// trackerDoc is the document of an API whose operations mention issues, in
// an order in which the ones that a program looks for come late.
const trackerDoc = `openapi: 3.0.3
info: {title: Tracker, version: "1"}
servers: [{url: https://tracker.example}]
paths:
  /events:
    post:
      operationId: events/create
      summary: Create an event
      description: An event may close an issue.
      responses: {"204": {description: done}}
  /issues/{id}/comments:
    post:
      operationId: issues/create-comment
      summary: Create an issue comment
      parameters: [{name: id, in: path, required: true, schema: {type: integer}}]
      responses: {"204": {description: done}}
  /issues:
    get:
      operationId: issues/list
      summary: List issues
      description: To create one, see issues/create.
      responses: {"204": {description: done}}
    post:
      operationId: issues/create
      summary: Create an issue
      description: |-
        Any user can create an issue.

        The issue is open.
      responses: {"204": {description: done}}
`

func TestSearchOrder(t *testing.T) {
	src, err := OpenAPI(context.Background(), API{Name: "tracker", Document: []byte(trackerDoc)})
	if err != nil {
		t.Fatal(err)
	}
	cs := connectMCP(t, Config{ExecOptions: std()}, src)
	for _, c := range []struct{ code, want string }{
		// Those with both words in their names and summaries first, the
		// shorter before the longer, then those that only mention one.
		{`[h["name"] for h in api.search("create issue")]`,
			"['tracker.issues/create', 'tracker.issues/create-comment', 'tracker.issues/list', 'tracker.events/create']"},
		{`[h["name"] for h in api.search("Issue CREATE", limit=1)]`, "['tracker.issues/create']"},
		{`[h["name"] for h in api.search("create issue", 2)]`, "['tracker.issues/create', 'tracker.issues/create-comment']"},
		{`api.search("create issue", limit=0)`, "[]"},
		{`api.search("create nothing")`, "[]"},
		// Only the first paragraph of the description.
		{`[(h["name"], h["doc"]) for h in api.search("issue open")]`, `[('tracker.issues/create', 'POST /issues\nCreate an issue')]`},
		// With no words, the order of the API.
		{`[h["name"] for h in api.search()] == [o["name"] for o in api.spec()["apis"][0]["operations"]]`, "True"},
	} {
		if got := value(t, cs, SearchTool, "import api\n"+c.code); got != c.want {
			t.Errorf("%s: %s, want %s", c.code, got, c.want)
		}
	}
	for _, limit := range []string{"-1", "1.5", `"3"`, "True"} {
		r, isError := runTool(t, cs, SearchTool, `import api
api.search("issue", limit=`+limit+`)`)
		if !isError || r.Exception == nil || !strings.HasPrefix(r.Exception.Message, "limit is the number of results") {
			t.Errorf("limit=%s: error %v, %+v", limit, isError, r.Exception)
		}
	}
}

func TestSearchLimit(t *testing.T) {
	var doc strings.Builder
	doc.WriteString(`{"openapi": "3.0.3", "info": {"title": "Many", "version": "1"}, "servers": [{"url": "https://many.example"}], "paths": {`)
	n := searchLimit + 5
	for i := range n {
		if i > 0 {
			doc.WriteString(",")
		}
		fmt.Fprintf(&doc, `"/lamps/%d": {"get": {"operationId": "lamp%d", "responses": {"204": {"description": "done"}}}}`, i, i)
	}
	doc.WriteString("}}")
	src, err := OpenAPI(context.Background(), API{Name: "many", Document: []byte(doc.String())})
	if err != nil {
		t.Fatal(err)
	}
	cs := connectMCP(t, Config{ExecOptions: std()}, src)
	want := fmt.Sprint([]int{searchLimit, n, searchLimit, n, 3})
	if got := value(t, cs, SearchTool, `import api
[len(api.search("lamp")), len(api.search("lamp", limit=None)), len(api.search()), len(api.search(limit=100)), len(api.search("lamp", limit=3))]`); strings.ReplaceAll(got, ",", "") != want {
		t.Errorf("the numbers of hits: %s, want %s", got, want)
	}
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		if want := fmt.Sprintf("at most %d of them", searchLimit); tool.Name == SearchTool && !strings.Contains(tool.Description, want) {
			t.Errorf("the description of search has no %q:\n%s", want, tool.Description)
		}
	}
}

func TestFirstParagraph(t *testing.T) {
	for text, want := range map[string]string{
		"":                                  "",
		"One line.":                         "One line.",
		"A sentence that\ngoes on.\n\nMore": "A sentence that goes on.",
		"\n\nA line.\r\n\r\nMore":           "A line.",
		"A line.\n  \nMore":                 "A line.",
	} {
		if got := firstParagraph(text); got != want {
			t.Errorf("firstParagraph(%q) = %q, want %q", text, got, want)
		}
	}
}

// The search of RPCs and functions, beside that of operations.
func TestSearchKinds(t *testing.T) {
	c := &catalog{index: []entry{
		newEntry("/shop.v1.Shop/Audit", "", "Audit checks the shop.", "/shop.v1.Shop/Audit\nAudit checks the shop.\nlamp"),
		newEntry("/shop.v1.Shop/ListLamps", "", "ListLamps lists the lamps\nof the shop.", "/shop.v1.Shop/ListLamps\nListLamps lists the lamps\nof the shop."),
		newEntry("lamp", "", "Returns a lamp.", "api.lamp()\nReturns a lamp."),
	}}
	want := []hit{
		{Name: "lamp", Doc: "Returns a lamp."},
		{Name: "/shop.v1.Shop/ListLamps", Doc: "ListLamps lists the lamps of the shop."},
		{Name: "/shop.v1.Shop/Audit", Doc: "Audit checks the shop."},
	}
	if got := c.search("Lamp", -1); !slices.Equal(got, want) {
		t.Errorf("search: %q, want %q", got, want)
	}
}

// The best hit has its whole description, unless that is too long.
func TestSearchDescribe(t *testing.T) {
	field := func(n int) string { return strings.Repeat("In grams. ", n) }
	doc := func(n int) string {
		return `{"openapi": "3.0.3", "info": {"title": "Lab", "version": "1"}, "servers": [{"url": "https://lab.example"}], "paths": {"/samples": {
"get": {"operationId": "listSamples", "summary": "List the samples", "description": "The oldest first.\n\nThose thrown away are there too.", "responses": {"200": {"description": "The samples.",
"content": {"application/json": {"schema": {"type": "array", "items": {"type": "object", "properties": {"weight": {"type": "integer", "description": "` + field(n) + `"}}}}}}}}},
"post": {"operationId": "addSample", "summary": "Add one of the samples", "responses": {"204": {"description": "done"}}}}}}`
	}
	greet := orochi.Tool{Name: "greet", Description: "greet(name)\n\nGreets.\n\nAnd waves.", Params: []string{"name"}, Call: func(context.Context, string) (string, error) { return `"hi"`, nil }}
	for _, c := range []struct {
		name  string
		grams int
		has   string
	}{
		{"short", 1, "True"},
		{"long", searchDescribeMax/10 + 1, "False"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src, err := OpenAPI(context.Background(), API{Name: "lab", Document: []byte(doc(c.grams))})
			if err != nil {
				t.Fatal(err)
			}
			cs := connectMCP(t, Config{Files: files(t), ExecOptions: std(greet)}, Server(ordersServer(newShop())), src)
			for code, want := range map[string]string{
				`[h["name"] for h in api.search("samples")]`:                                  "['lab.listSamples', 'lab.addSample']",
				`["describe" in h for h in api.search("samples")]`:                            "[" + c.has + ", False]",
				`api.search("samples")[0].get("describe") == api.describe("lab.listSamples")`: c.has,
				`"thrown away" in api.search("samples")[0].get("describe", "")`:               c.has,
				`"In grams." in api.search("samples", limit=1)[0].get("describe", "")`:        c.has,
				`(h := api.search("ListOrders")[0])["describe"] == api.describe(h["name"])`:   "True",
				`(h := api.search("greet")[0])["describe"] == api.describe("greet") != ""`:    "True",
				`any("describe" in h for h in api.search())`:                                  "False",
				`api.search("samples", limit=0)`:                                              "[]",
			} {
				if got := value(t, cs, SearchTool, code); got != want {
					t.Errorf("%s: %s, want %s", code, got, want)
				}
			}
		})
	}
}
