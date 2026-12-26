package connectgo

import (
	"cmp"
	"slices"
	"strings"
)

// searchLimit is the number of hits that api.search returns when the program
// gives no limit: enough for the right one to be among them in an API of a
// thousand operations, and few enough for a model to read.
const searchLimit = 20

// searchDescribeMax is the length in bytes up to which api.search returns the
// best hit with its description, so that a program can call it without
// describe: it is mostly the right one. The description is whole or not there
// at all: models take one that leaves something out for all that there is, and
// miss the unit of a field or what a code means.
const searchDescribeMax = 8000

// A hit is an RPC, an operation or a function that search found: the
// procedure of the RPC, or the name of the operation or the function, and
// the first paragraph of its description. The best hit has what describe
// returns for it too.
type hit struct {
	Name     string `json:"name"`
	Doc      string `json:"doc"`
	Describe string `json:"describe,omitempty"`
}

// An entry is what search knows of an RPC, an operation or a function.
type entry struct {
	hit  hit
	head string // its name and the first paragraph of its description, in lower case
	text string // all that search looks in, in lower case
}

// newEntry returns the entry of what is called name and described by doc.
// how is how it is called, when its name does not say it.
func newEntry(name, how, doc, text string) entry {
	doc = firstParagraph(doc)
	return entry{
		hit:  hit{Name: name, Doc: strings.TrimSpace(how + "\n" + doc)},
		head: strings.ToLower(name + "\n" + doc),
		text: strings.ToLower(text),
	}
}

// entries returns the entries of the RPCs, the operations and the functions.
func (c *catalog) entries() []entry {
	var out []entry
	for _, s := range c.services {
		for _, m := range s.methods {
			out = append(out, newEntry(m.spec.Procedure, "", m.doc, c.searchText(s, m)))
		}
	}
	for _, r := range c.apis {
		for _, o := range r.ops {
			out = append(out, newEntry(o.name, o.method+" "+o.path, o.doc, c.searchTextOp(o)))
		}
	}
	for _, f := range c.functions {
		out = append(out, newEntry(f.name, "", f.doc, f.signature+"\n"+f.doc))
	}
	return out
}

// search returns the RPCs, operations and functions whose text has every
// word of query, in any case, and only the first limit of them unless limit
// is negative. Those with the most words of query in their heads come first,
// and of these those with the shortest heads, which say the least else: for
// "create issue", the operation that creates an issue comes before those
// that create a comment on an issue, and before those that only mention the
// words. With no words, they are all in the order of the API, and none is the
// best.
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
	}
	if len(words) > 0 && len(hits) > 0 {
		if text, err := c.describe(hits[0].Name); err == nil && len(text) <= searchDescribeMax {
			hits[0].Describe = text
		}
	}
	return hits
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
