package llm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
)

// Schema is a job's output schema, kept in two forms:
//
//   - the full schema, which every output is validated against here, with
//     github.com/google/jsonschema-go (already a dependency through the MCP
//     SDK; draft 2020-12; "format" is not checked);
//   - the wire schema, sent to the Claude API as structured output, with the
//     keywords the API rejects removed.
//
// Structured outputs, as documented on 10 Dec 2026
// (https://platform.claude.com/docs/en/build-with-claude/structured-outputs):
// the schema goes in output_config.format as {"type": "json_schema",
// "schema": ...}; objects need "additionalProperties": false; "oneOf" and
// "not" are not supported; numerical constraints (minimum, maximum,
// multipleOf), string constraints (minLength, maxLength) and array
// constraints beyond a minItems of 0 or 1 are not supported, and an
// unsupported feature is a 400. The SDK helpers drop those constraints from
// the schema they send, note them in the description and validate the full
// schema locally; Schema does the same. So a limit such as "at most 3 links"
// (PRD 7.2) guides the model through the description and is enforced here.
//
// The page does not say whether the root may be an array (Appendix C's
// extraction prompt asks for one); PR 7 should wrap it in an object. It also
// says capitalisation of enum values is not guaranteed ("typically in the
// first letter of a word following a space"), and the check here is exact,
// so job schemas should use single lowercase words as enum values.
type Schema struct {
	full *jsonschema.Resolved
	wire json.RawMessage
	// strict says the wire schema meets OpenAI's strict mode (strictOK).
	strict bool
}

// NewSchema parses and resolves a JSON schema. Every object schema gets
// "additionalProperties": false if it has none; a schema that sets it to
// anything else, or uses oneOf or not, is refused, because the API would
// refuse it at call time.
func NewSchema(raw []byte) (*Schema, error) {
	m, err := decodeSchemaObject(raw)
	if err != nil {
		return nil, err
	}
	if err := walkSchema(m, closeObjects); err != nil {
		return nil, fmt.Errorf("llm: schema: %w", err)
	}
	full, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("llm: schema: %w", err)
	}
	var js jsonschema.Schema
	if err := json.Unmarshal(full, &js); err != nil {
		return nil, fmt.Errorf("llm: schema: %w", err)
	}
	resolved, err := js.Resolve(nil)
	if err != nil {
		return nil, fmt.Errorf("llm: schema: %w", err)
	}
	// Strip a fresh copy, so the full form keeps its constraints.
	w, err := decodeSchemaObject(full)
	if err != nil {
		return nil, err
	}
	if err := walkSchema(w, stripUnsupported); err != nil {
		return nil, fmt.Errorf("llm: schema: %w", err)
	}
	wire, err := json.Marshal(w)
	if err != nil {
		return nil, fmt.Errorf("llm: schema: %w", err)
	}
	return &Schema{full: resolved, wire: wire, strict: strictOK(w)}, nil
}

// strictOK reports whether a wire schema meets OpenAI's strict structured
// outputs (https://developers.openai.com/api/docs/guides/structured-outputs,
// "Supported schemas", checked 15 Dec 2026): the root is an object, not
// anyOf; every object lists all its properties in "required" and has
// "additionalProperties": false (closeObjects sees to that); and none of
// allOf, not, dependentRequired, dependentSchemas, if, then, else and
// patternProperties is used. The wire schema already lacks the string,
// number and array limits fine-tuned models refuse. The size limits (5000
// properties, 10 levels, 1000 enum values) are not checked: the job schemas
// are far inside them, and going over is a 400, not a wrong answer.
func strictOK(root map[string]any) bool {
	if _, ok := root["anyOf"]; ok || !isObjectSchema(root) {
		return false
	}
	ok := true
	_ = walkSchema(root, func(m map[string]any) error {
		for _, k := range []string{"allOf", "not", "dependentRequired", "dependentSchemas", "if", "then", "else", "patternProperties"} {
			if _, has := m[k]; has {
				ok = false
			}
		}
		props, _ := m["properties"].(map[string]any)
		required := map[any]bool{}
		if list, isList := m["required"].([]any); isList {
			for _, r := range list {
				required[r] = true
			}
		}
		for p := range props {
			if !required[p] {
				ok = false
			}
		}
		return nil
	})
	return ok
}

// MustSchema is NewSchema for schemas written into the code; it panics on a
// bad one, so the mistake shows at start-up and in tests.
func MustSchema(raw string) *Schema {
	s, err := NewSchema([]byte(raw))
	if err != nil {
		panic(err)
	}
	return s
}

func decodeSchemaObject(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // keep numbers exactly as written
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("llm: schema: not valid JSON: %w", err)
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("llm: schema: must be a JSON object")
	}
	return m, nil
}

// walkSchema calls fn on m and on every subschema below it, parents first.
func walkSchema(m map[string]any, fn func(map[string]any) error) error {
	if err := fn(m); err != nil {
		return err
	}
	visit := func(v any) error {
		if s, ok := v.(map[string]any); ok {
			return walkSchema(s, fn)
		}
		return nil
	}
	for _, key := range []string{"properties", "patternProperties", "$defs", "definitions", "dependentSchemas"} {
		if mm, ok := m[key].(map[string]any); ok {
			for _, k := range sortedKeys(mm) {
				if err := visit(mm[k]); err != nil {
					return err
				}
			}
		}
	}
	for _, key := range []string{"items", "additionalItems", "unevaluatedItems", "contains",
		"additionalProperties", "unevaluatedProperties", "propertyNames", "not", "if", "then", "else"} {
		if err := visit(m[key]); err != nil {
			return err
		}
	}
	for _, key := range []string{"prefixItems", "allOf", "anyOf", "oneOf"} {
		if arr, ok := m[key].([]any); ok {
			for _, v := range arr {
				if err := visit(v); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func isObjectSchema(m map[string]any) bool {
	if _, ok := m["properties"]; ok {
		return true
	}
	switch t := m["type"].(type) {
	case string:
		return t == "object"
	case []any:
		for _, x := range t {
			if x == "object" {
				return true
			}
		}
	}
	return false
}

// closeObjects enforces the API's rules that the full schema must follow too.
func closeObjects(m map[string]any) error {
	for _, k := range []string{"oneOf", "not"} {
		if _, ok := m[k]; ok {
			return fmt.Errorf("%q is not supported by structured outputs (use anyOf)", k)
		}
	}
	if ap, ok := m["additionalProperties"]; ok {
		if ap != false {
			return errors.New(`"additionalProperties" must be false for structured outputs`)
		}
	} else if isObjectSchema(m) {
		m["additionalProperties"] = false
	}
	return nil
}

// unsupportedKeywords are the constraints the API rejects, removed from the
// wire schema only.
var unsupportedKeywords = []string{
	"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf",
	"minLength", "maxLength",
	"maxItems", "uniqueItems", "minContains", "maxContains",
	"minProperties", "maxProperties",
}

// stripUnsupported removes them and notes them in the description, as the
// SDK helpers do, so the model still sees the limit.
func stripUnsupported(m map[string]any) error {
	var notes []string
	for _, k := range unsupportedKeywords {
		if v, ok := m[k]; ok {
			notes = append(notes, fmt.Sprintf("%s: %v", k, v))
			delete(m, k)
		}
	}
	if v, ok := m["minItems"]; ok {
		if n, isNum := v.(json.Number); !isNum || (n.String() != "0" && n.String() != "1") {
			notes = append(notes, fmt.Sprintf("minItems: %v", v))
			delete(m, "minItems")
		}
	}
	if len(notes) > 0 {
		desc, _ := m["description"].(string)
		m["description"] = strings.TrimSpace(desc + " {" + strings.Join(notes, ", ") + "}")
	}
	return nil
}

// check parses the model's text as exactly one JSON value and validates it
// against the full schema. It returns the value compacted.
func (s *Schema) check(kind JobKind, text string) (json.RawMessage, error) {
	dec := json.NewDecoder(strings.NewReader(text))
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, &OutputError{JobKind: kind, Reason: "not valid JSON", detail: err.Error()}
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, &OutputError{JobKind: kind, Reason: "text after the JSON value"}
	}
	if err := s.full.Validate(v); err != nil {
		return nil, &OutputError{JobKind: kind, Reason: "does not match the schema", detail: err.Error()}
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(text)); err != nil {
		return nil, &OutputError{JobKind: kind, Reason: "not valid JSON", detail: err.Error()}
	}
	return buf.Bytes(), nil
}
