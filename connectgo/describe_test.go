package connectgo

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// manyFields returns an object in JSON Schema: n strs with long names,
// then more.
func manyFields(n int, more string) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, `"a_field_with_quite_a_long_name_%d": {"type": "string"}, `, i)
	}
	return `{"type": "object", "properties": {` + b.String() + more + `}}`
}

// TestDescribeLargeResponse describes an operation whose request and
// response reach types of more than describeMax bytes.
func TestDescribeLargeResponse(t *testing.T) {
	ref := func(name string) string { return `{"$ref": "#/components/schemas/` + name + `"}` }
	list := func(name string) string { return `{"type": "array", "items": ` + ref(name) + `}` }
	n := describeMax / 40 // fields that are more than describeMax bytes in Python
	doc := `{"openapi": "3.0.3", "info": {"title": "Big", "version": "1"}, "servers": [{"url": "https://big.example"}],
"paths": {"/lamps": {"post": {"operationId": "findLamps",
  "requestBody": {"required": true, "content": {"application/json": {"schema": ` + ref("Filter") + `}}},
  "responses": {"200": {"description": "ok", "content": {"application/json": {"schema": ` + ref("Page") + `}}}}}}},
"components": {"schemas": {
  "Filter": ` + manyFields(n, `"range": `+ref("Range")) + `,
  "Range": ` + manyFields(n, `"unit": `+ref("Unit")) + `,
  "Unit": {"type": "string", "enum": ["lumen", "watt"]},
  "Page": {"type": "object", "properties": {"lamps": ` + list("Lamp") + `}},
  "Lamp": ` + manyFields(n, `"maker": `+ref("Maker")+`, "unit": `+ref("Unit")+`, "rooms": `+list("Room")) + `,
  "Maker": {"type": "object", "properties": {"city": ` + ref("City") + `}},
  "City": {"type": "object", "properties": {"zip": {"type": "string"}}},
  "Room": {"type": "object", "properties": {"floor": {"type": "integer"}}}}}}`
	src, err := OpenAPI(context.Background(), API{Name: "big", Document: []byte(doc)})
	if err != nil {
		t.Fatal(err)
	}
	cs := connectMCP(t, Config{ExecOptions: std()}, src)
	got := unrepr(t, value(t, cs, SearchTool, `import api
api.describe("big.findLamps")`))
	// The whole request, however large, and the wrapped type of the
	// response, but not what is past it.
	for _, want := range []string{"\nclass Filter(", "\nclass Range(", "\nUnit = Literal[", "\nclass Page(", "\nclass Lamp("} {
		if strings.Count(got, want) != 1 {
			t.Errorf("describe has %d of %q:\n%s", strings.Count(got, want), want, got)
		}
	}
	for _, not := range []string{"class Maker(", "class Room(", "class City("} {
		if strings.Contains(got, not) {
			t.Errorf("describe has %q:\n%s", not, got)
		}
	}
	if want := "\n\n# api.describe(name) gives each of the types that are not here: Maker, Room\n"; !strings.HasSuffix(got, want) {
		t.Errorf("describe does not end with %q:\n%s", want, got)
	}
	// The types that it names, with what they reach.
	got = unrepr(t, value(t, cs, SearchTool, `api.describe("Maker")`))
	if !strings.Contains(got, "class Maker(") || !strings.Contains(got, "class City(") || strings.Contains(got, "not here") {
		t.Errorf("describe(Maker):\n%s", got)
	}
	// A type is cut as a response is.
	got = unrepr(t, value(t, cs, SearchTool, `api.describe("Lamp")`))
	if !strings.HasPrefix(got, "class Lamp(") || !strings.HasSuffix(got, "not here: Maker, Room, Unit\n") {
		t.Errorf("describe(Lamp):\n%s", got)
	}
}
