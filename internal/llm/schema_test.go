package llm

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// placeSchema is shaped like job place's output (PRD 7.2): a thread and up
// to 3 proposed links. It uses constraints the API does not accept.
const placeSchema = `{
  "type": "object",
  "properties": {
    "thread_id": {"type": "integer", "minimum": 1},
    "links": {
      "type": "array",
      "description": "Proposed links.",
      "maxItems": 3,
      "items": {
        "type": "object",
        "properties": {
          "entry_id": {"type": "integer"},
          "relation": {"type": "string", "enum": ["supports", "contradicts", "duplicates"]},
          "note": {"type": "string", "maxLength": 200}
        },
        "required": ["entry_id", "relation", "note"]
      }
    }
  },
  "required": ["thread_id", "links"]
}`

func wireOf(t *testing.T, s *Schema) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(s.wire, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSchemaWireDropsWhatTheAPIRejects(t *testing.T) {
	w := wireOf(t, MustSchema(placeSchema))
	if w["additionalProperties"] != false {
		t.Errorf("root additionalProperties = %v, want false", w["additionalProperties"])
	}
	props := w["properties"].(map[string]any)
	thread := props["thread_id"].(map[string]any)
	if _, ok := thread["minimum"]; ok {
		t.Errorf("minimum sent: %v", thread)
	}
	if thread["description"] != "{minimum: 1}" {
		t.Errorf("thread_id description = %q", thread["description"])
	}
	links := props["links"].(map[string]any)
	if _, ok := links["maxItems"]; ok {
		t.Errorf("maxItems sent: %v", links)
	}
	if links["description"] != "Proposed links. {maxItems: 3}" {
		t.Errorf("links description = %q", links["description"])
	}
	item := links["items"].(map[string]any)
	if item["additionalProperties"] != false {
		t.Errorf("items additionalProperties = %v, want false", item["additionalProperties"])
	}
	note := item["properties"].(map[string]any)["note"].(map[string]any)
	if _, ok := note["maxLength"]; ok {
		t.Errorf("maxLength sent: %v", note)
	}
	rel := item["properties"].(map[string]any)["relation"].(map[string]any)
	if !reflect.DeepEqual(rel["enum"], []any{"supports", "contradicts", "duplicates"}) {
		t.Errorf("enum changed: %v", rel["enum"])
	}
}

func TestSchemaMinItems(t *testing.T) {
	s := MustSchema(`{"type":"object","properties":{
		"a":{"type":"array","items":{"type":"string"},"minItems":1},
		"b":{"type":"array","items":{"type":"string"},"minItems":2}},"required":["a","b"]}`)
	props := wireOf(t, s)["properties"].(map[string]any)
	if props["a"].(map[string]any)["minItems"] == nil {
		t.Error("minItems 1 was dropped; the API accepts 0 and 1")
	}
	if props["b"].(map[string]any)["minItems"] != nil {
		t.Error("minItems 2 was sent; the API accepts only 0 and 1")
	}
	// The full schema still enforces minItems 2.
	if _, err := s.check(Place, `{"a":["x"],"b":["y"]}`); !errors.Is(err, ErrBadOutput) {
		t.Fatalf("one item in b: err = %v, want ErrBadOutput", err)
	}
}

func TestNewSchemaRefuses(t *testing.T) {
	for name, raw := range map[string]string{
		"not JSON":                    `{"type":`,
		"not an object":               `["object"]`,
		"oneOf":                       `{"oneOf":[{"type":"string"},{"type":"integer"}]}`,
		"nested not":                  `{"type":"object","properties":{"a":{"not":{"type":"string"}}}}`,
		"additionalProperties true":   `{"type":"object","additionalProperties":true}`,
		"additionalProperties schema": `{"type":"object","properties":{"a":{"type":"object","additionalProperties":{"type":"string"}}}}`,
		"bad pattern":                 `{"type":"string","pattern":"("}`,
	} {
		if _, err := NewSchema([]byte(raw)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestSchemaCheck(t *testing.T) {
	s := MustSchema(placeSchema)
	ok := `{"thread_id": 3, "links": [{"entry_id": 412, "relation": "supports", "note": "same result"}]}`
	out, err := s.check(Place, "\n"+ok+"\n")
	if err != nil {
		t.Fatalf("valid output rejected: %v", err)
	}
	if string(out) != `{"thread_id":3,"links":[{"entry_id":412,"relation":"supports","note":"same result"}]}` {
		t.Fatalf("output = %s", out)
	}

	link := `{"entry_id": 1, "relation": "supports", "note": "n"}`
	for name, text := range map[string]string{
		"not JSON":             `Here is the JSON: {"thread_id": 3}`,
		"two values":           ok + ok,
		"missing field":        `{"thread_id": 3}`,
		"wrong type":           `{"thread_id": "3", "links": []}`,
		"not an integer":       `{"thread_id": 2.5, "links": []}`,
		"below minimum":        `{"thread_id": 0, "links": []}`,
		"too many links":       `{"thread_id": 3, "links": [` + strings.Repeat(link+",", 3) + link + `]}`,
		"note too long":        `{"thread_id": 3, "links": [{"entry_id": 1, "relation": "supports", "note": "` + strings.Repeat("x", 201) + `"}]}`,
		"unknown relation":     `{"thread_id": 3, "links": [{"entry_id": 1, "relation": "Supports", "note": "n"}]}`,
		"extra property":       `{"thread_id": 3, "links": [], "confidence": 0.9}`,
		"extra nested":         `{"thread_id": 3, "links": [{"entry_id": 1, "relation": "supports", "note": "n", "x": 1}]}`,
		"empty":                ``,
		"JSON null for object": `null`,
	} {
		_, err := s.check(Place, text)
		var oe *OutputError
		if !errors.As(err, &oe) || !errors.Is(err, ErrBadOutput) {
			t.Errorf("%s: err = %v, want an OutputError", name, err)
		}
	}
}

// The validator's own message quotes the offending value, and the model's
// output can quote entry text. Error() must not.
func TestSchemaCheckErrorHidesOutput(t *testing.T) {
	const secret = "SENTINEL-entry-text-6b1d"
	s := MustSchema(placeSchema)
	for _, text := range []string{
		`{"thread_id": "` + secret + `", "links": []}`,
		`{"thread_id": 1, "links": [{"entry_id": 1, "relation": "` + secret + `", "note": "n"}]}`,
		secret,
	} {
		_, err := s.check(Place, text)
		if err == nil {
			t.Fatalf("accepted %s", text)
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error quotes the output: %v", err)
		}
	}
}
