// Package schema reads the parts of a JSON Schema that tell a model how to
// call a tool, and writes them as types of the language of a program.
package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// Schema is the part of a JSON Schema that a signature shows.
type Schema struct {
	Type        types      `json:"type"`
	Description string     `json:"description"`
	Enum        []any      `json:"enum"`
	Items       *Schema    `json:"items"`
	Properties  properties `json:"properties"`
	Required    []string   `json:"required"`
	AnyOf       []*Schema  `json:"anyOf"`
	OneOf       []*Schema  `json:"oneOf"`
}

// Parse reads a schema. No text is a schema that says nothing.
func Parse(text json.RawMessage) (*Schema, error) {
	s := new(Schema)
	if len(text) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(text, s); err != nil {
		return nil, err
	}
	return s, nil
}

// UnmarshalJSON takes a schema that is not an object, such as true, as one
// that says nothing.
func (s *Schema) UnmarshalJSON(b []byte) error {
	if b = bytes.TrimSpace(b); len(b) == 0 || b[0] != '{' {
		return nil
	}
	type plain Schema
	return json.Unmarshal(b, (*plain)(s))
}

// types is the "type" of a schema: a name or a list of names.
type types []string

func (t *types) UnmarshalJSON(b []byte) error {
	if b = bytes.TrimSpace(b); len(b) != 0 && b[0] == '[' {
		return json.Unmarshal(b, (*[]string)(t))
	}
	var one string
	if err := json.Unmarshal(b, &one); err != nil {
		return err
	}
	*t = types{one}
	return nil
}

// Property is a property of an object.
type Property struct {
	Name   string
	Schema Schema
}

// properties are in the order of the text, which a map would lose.
type properties []Property

func (p *properties) UnmarshalJSON(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return errors.New("properties is not an object")
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return err
		}
		one := Property{Name: key.(string)}
		if err := dec.Decode(&one.Schema); err != nil {
			return err
		}
		*p = append(*p, one)
	}
	return nil
}

// Requires reports whether the property called name is required.
func (s *Schema) Requires(name string) bool { return slices.Contains(s.Required, name) }

// Notes are the descriptions of the properties, a line for each that has one.
func (s *Schema) Notes() []string {
	var notes []string
	for _, p := range s.Properties {
		if d := strings.Join(strings.Fields(p.Schema.Description), " "); d != "" {
			notes = append(notes, p.Name+": "+d)
		}
	}
	return notes
}

// Syntax writes the types of a language.
type Syntax struct {
	// Names are the names of the types of JSON Schema, and of "any".
	Names map[string]string
	// List is the type of a list of items.
	List func(item string) string
	// Enum is the type of one of values.
	Enum func(values []any) string
	// Field is a property of an object.
	Field func(name string, required bool, typ string) string
}

// Type writes the type of s.
func (x *Syntax) Type(s *Schema) string { return x.typeOf(s, 0) }

// Object writes an object with the properties of s.
func (x *Syntax) Object(s *Schema) string { return x.object(s, 0) }

func (x *Syntax) object(s *Schema, depth int) string {
	fields := make([]string, len(s.Properties))
	for i := range s.Properties {
		p := &s.Properties[i]
		fields[i] = x.Field(p.Name, s.Requires(p.Name), x.typeOf(&p.Schema, depth+1))
	}
	return "{" + strings.Join(fields, ", ") + "}"
}

// typeOf writes a type as a hint: the parts that lie too deep are "any".
func (x *Syntax) typeOf(s *Schema, depth int) string {
	unknown := x.Names["any"]
	if s == nil || depth > 5 {
		return unknown
	}
	if len(s.Enum) != 0 {
		return x.Enum(s.Enum)
	}
	var union []string
	add := func(t string) {
		if !slices.Contains(union, t) {
			union = append(union, t)
		}
	}
	for _, one := range append(slices.Clone(s.AnyOf), s.OneOf...) {
		add(x.typeOf(one, depth))
	}
	if len(union) == 0 {
		for _, t := range s.Type {
			switch name, ok := x.Names[t]; {
			case t == "array":
				add(x.List(x.typeOf(s.Items, depth+1)))
			case t == "object" && len(s.Properties) != 0:
				add(x.object(s, depth))
			case ok:
				add(name)
			default:
				add(unknown)
			}
		}
	}
	if len(union) == 0 || slices.Contains(union, unknown) {
		return unknown
	}
	return strings.Join(union, " | ")
}

// Text writes a value in JSON. An escaped <, > or & would only take tokens.
func Text(v any) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "..."
	}
	return strings.TrimSuffix(b.String(), "\n")
}
