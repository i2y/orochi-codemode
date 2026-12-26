package connectgo

import (
	"cmp"
	"slices"
	"strings"

	"connectrpc.com/connect/v2"
)

// searchLimit is the number of hits that api.search returns when the program
// gives no limit: enough for the right one to be among them in an API of a
// thousand operations, and few enough for a model to read.
const searchLimit = 20

// searchCalls is the number of hits, the best ones, that api.search returns
// with how to call them, so that a program can often do without describe: the
// right one is mostly among them, and more would only take tokens.
const searchCalls = 3

// A hit is an RPC, an operation or a function that search found: the
// procedure of the RPC, or the name of the operation or the function, and
// the first paragraph of its description. The best hits have how to call
// them too.
type hit struct {
	Name string `json:"name"`
	Doc  string `json:"doc"`
	Call string `json:"call,omitempty"`
}

// An entry is what search knows of an RPC, an operation or a function.
type entry struct {
	hit  hit
	head string // its name and the first paragraph of its description, in lower case
	text string // all that search looks in, in lower case
	call func() string
}

// newEntry returns the entry of what is called name and described by doc.
// how is the method and the path of an operation, and call returns how a
// program calls it.
func newEntry(name, how, doc, text string, call func() string) entry {
	doc = firstParagraph(doc)
	return entry{
		hit:  hit{Name: name, Doc: strings.TrimSpace(how + "\n" + doc)},
		head: strings.ToLower(name + "\n" + doc),
		text: strings.ToLower(text),
		call: call,
	}
}

// entries returns the entries of the RPCs, the operations and the functions.
func (c *catalog) entries() []entry {
	var out []entry
	for _, s := range c.services {
		for _, m := range s.methods {
			out = append(out, newEntry(m.spec.Procedure, "", m.doc, c.searchText(s, m), func() string { return c.callLine(m) }))
		}
	}
	for _, r := range c.apis {
		for _, o := range r.ops {
			out = append(out, newEntry(o.name, o.method+" "+o.path, o.doc, c.searchTextOp(o), func() string { return c.restCallLine(o) }))
		}
	}
	for _, f := range c.functions {
		out = append(out, newEntry(f.name, "", f.doc, f.signature+"\n"+f.doc, func() string { return f.signature }))
	}
	return out
}

// search returns the RPCs, operations and functions whose text has every
// word of query, in any case, and only the first limit of them unless limit
// is negative. Those with the most words of query in their heads come first,
// and of these those with the shortest heads, which say the least else: for
// "create issue", the operation that creates an issue comes before those
// that create a comment on an issue, and before those that only mention the
// words. With no words, they are all in the order of the API.
func (c *catalog) search(query string, limit int) []hit {
	words := strings.Fields(strings.ToLower(query))
	type match struct {
		entry
		words int // of query, in the head
	}
	var found []match
	for _, e := range c.index {
		if slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(e.text, w) }) {
			continue
		}
		m := match{entry: e}
		for _, w := range words {
			if strings.Contains(e.head, w) {
				m.words++
			}
		}
		found = append(found, m)
	}
	if len(words) > 0 {
		slices.SortStableFunc(found, func(a, b match) int {
			return cmp.Or(cmp.Compare(b.words, a.words), cmp.Compare(len(a.head), len(b.head)))
		})
	}
	if limit >= 0 && len(found) > limit {
		found = found[:limit]
	}
	hits := make([]hit, len(found))
	for i, m := range found {
		hits[i] = m.hit
		if len(words) > 0 && i < searchCalls {
			hits[i].Call = m.call()
		}
	}
	return hits
}

// callLine returns how a program calls m, in a line: the fields of the
// request, and the keys of the response.
func (c *catalog) callLine(m *method) string {
	params := []string{pyString(m.spec.Procedure)}
	fields := m.desc.Input().Fields()
	for i := range fields.Len() {
		typ, _ := c.fieldType(fields.Get(i), false)
		params = append(params, declare(string(fields.Get(i).Name()), typ, "..."))
	}
	out := c.typeName(m.desc.Output(), false)
	if _, ok := wellKnown[m.desc.Output().FullName()]; !ok {
		var keys []string
		fields := m.desc.Output().Fields()
		for i := range fields.Len() {
			keys = append(keys, string(fields.Get(i).Name()))
		}
		out = shape(keys)
	}
	if m.spec.StreamType == connect.StreamTypeServer {
		params = append(params, "limit: int | None = None")
		out = "list[" + out + "]"
	}
	return c.module + ".call(" + strings.Join(params, ", ") + ") -> " + out
}

// restCallLine returns how a program calls o, as callLine does.
func (c *catalog) restCallLine(o *operation) string {
	params := []string{pyString(o.name)}
	for _, f := range c.requestFields(o, nil) {
		value := ""
		if !f.required {
			value = cmp.Or(f.value, "...")
		}
		params = append(params, declare(f.key, f.typ, value))
	}
	var deps []*schemaType
	out := c.resultType(o, &deps)
	for _, t := range deps {
		if (out == t.name || out == "list["+t.name+"]") && isObject(t.schema) && !t.alias {
			var keys []string
			for _, p := range properties(t.schema) {
				keys = append(keys, p.key)
			}
			out = strings.Replace(out, t.name, shape(keys), 1)
			break
		}
	}
	return c.module + ".call(" + strings.Join(params, ", ") + ") -> " + out
}

// declare returns a parameter as a function of Python declares it, with a
// value when it can be left out. A key that is no keyword is in quotes.
func declare(key, typ, value string) string {
	if !isIdent(key) {
		key = pyString(key)
	}
	if value != "" {
		return key + ": " + typ + " = " + value
	}
	return key + ": " + typ
}

// shapeMax is the length in bytes of the keys of a response in a call line
// after which it leaves out the rest.
const shapeMax = 300

// shape returns a dict by its keys.
func shape(keys []string) string {
	size := 0
	for i, k := range keys {
		if size += len(k) + 2; size > shapeMax {
			keys = append(keys[:i:i], "...")
			break
		}
	}
	return "{" + strings.Join(keys, ", ") + "}"
}

// firstParagraph returns the first paragraph of text, in one line: the
// comments of a .proto break their lines inside a sentence.
func firstParagraph(text string) string {
	var lines []string
	for l := range strings.Lines(strings.TrimSpace(text)) {
		if l = strings.TrimSpace(l); l == "" {
			break
		}
		lines = append(lines, l)
	}
	return oneLine(strings.Join(lines, " "))
}
