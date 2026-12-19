package codemode

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/i2y/orochi"
	"github.com/i2y/orochi-codemode/internal/schema"
)

// Tool returns the orochi.Tool by which a program calls a tool of a framework.
// call gets the arguments as a JSON object, which params, a JSON Schema,
// describes. A panic in call is the error of the call: the program runs in
// this process, which a panic would end.
//
// The Python name of the tool is name, or the closest identifier to it. Its
// Description is its signature in Python, then description and a line for
// each parameter that has a description.
func Tool(name, description string, params json.RawMessage, call func(ctx context.Context, args string) (string, error)) (orochi.Tool, error) {
	if call == nil {
		return orochi.Tool{}, fmt.Errorf("codemode: tool %q has no call", name)
	}
	pyName, names, doc, err := signature(name, description, params)
	if err != nil {
		return orochi.Tool{}, fmt.Errorf("codemode: tool %q: %w", name, err)
	}
	return orochi.Tool{
		Name:        pyName,
		Description: doc,
		Params:      names,
		Call: func(ctx context.Context, args string) (out string, err error) {
			defer func() {
				if r := recover(); r != nil {
					out, err = "", fmt.Errorf("the tool panicked: %v", r)
				}
			}()
			return call(ctx, args)
		},
	}, nil
}

var python = schema.Syntax{
	Names: map[string]string{
		"any": "Any", "string": "str", "integer": "int", "number": "float", "boolean": "bool", "null": "None", "object": "dict",
	},
	List: func(item string) string { return "list[" + item + "]" },
	Enum: func(values []any) string {
		texts := make([]string, len(values))
		for i, v := range values {
			texts[i] = literal(v)
		}
		return "Literal[" + strings.Join(texts, ", ") + "]"
	},
	Field: func(name string, required bool, typ string) string {
		if !required {
			name += "?"
		}
		return schema.Text(name) + ": " + typ
	},
}

// literal writes a value of JSON in Python.
func literal(v any) string {
	switch v := v.(type) {
	case nil:
		return "None"
	case bool:
		if v {
			return "True"
		}
		return "False"
	}
	return schema.Text(v)
}

var pythonKeywords = strings.Fields(`False None True and as assert async await break class continue def del
elif else except finally for from global if import in is lambda nonlocal not or pass raise return try while with yield`)

// signature makes a tool a Python function: its name, its parameters in the
// order of a call, and its signature with the descriptions. The required
// parameters come first, and each group is in the order of the schema.
func signature(name, description string, params json.RawMessage) (pyName string, names []string, doc string, err error) {
	s, err := schema.Parse(params)
	if err != nil {
		return "", nil, "", fmt.Errorf("its parameters: %w", err)
	}
	pyName = pythonName(name)
	var required, optional, requiredNames, optionalNames, byKey []string
	for i := range s.Properties {
		p := &s.Properties[i]
		typ := python.Type(&p.Schema)
		need := s.Requires(p.Name)
		switch {
		case pythonName(p.Name) != p.Name:
			// A keyword argument cannot spell this name.
			word := "optional"
			if need {
				word = "required"
			}
			byKey = append(byKey, fmt.Sprintf("Pass %q (%s, %s) as **{%q: ...}.", p.Name, typ, word, p.Name))
		case need:
			required = append(required, p.Name+": "+typ)
			requiredNames = append(requiredNames, p.Name)
		default:
			optional = append(optional, p.Name+": "+typ+" = ...")
			optionalNames = append(optionalNames, p.Name)
		}
	}
	names = append(requiredNames, optionalNames...)
	var b strings.Builder
	fmt.Fprintf(&b, "%s(%s)", pyName, strings.Join(append(required, optional...), ", "))
	if d := strings.TrimSpace(description); d != "" {
		b.WriteString("\n    " + strings.ReplaceAll(d, "\n", "\n    "))
	}
	for _, n := range append(s.Notes(), byKey...) {
		b.WriteString("\n    " + n)
	}
	return pyName, names, b.String(), nil
}

// pythonName is name, or the closest Python identifier to it.
func pythonName(name string) string {
	id := strings.Map(func(r rune) rune {
		if r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return r
		}
		return '_'
	}, name)
	switch {
	case id == "" || id[0] >= '0' && id[0] <= '9':
		return "_" + id
	case slices.Contains(pythonKeywords, id) || id == "ToolError":
		return id + "_"
	}
	return id
}
