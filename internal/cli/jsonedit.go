package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
)

// Editing a Claude Code settings file or a Codex hooks.json without
// disturbing what others put there (PRD 11.1: "preserving other hooks").
// A round trip through map[string]any would sort the keys, turn numbers into
// floats and escape "&&" in other people's commands, so values nomiso does
// not touch stay as their raw bytes; only the hooks object and the event
// arrays it changes are re-encoded. The result is indented like the
// original, so adding and then removing nomiso's entries gives back the same
// bytes for a file in the usual layout.
//
// Both tools use the same shape (code.claude.com/docs/en/hooks and
// learn.chatgpt.com/docs/hooks, checked 10 Dec 2026):
//
//	{"hooks": {"Stop": [{"matcher": "…", "hooks": [{"type": "command", "command": "…"}]}]}}
//
// nomiso appends one matcher group of its own to each event, last: Codex
// keys a hook's trust by its position (file:event:group:handler), so other
// groups keep their positions and their trust.

// object is a JSON object that keeps its keys in order and its values raw.
type object struct {
	keys []string
	vals map[string]json.RawMessage
}

func newObject() *object { return &object{vals: map[string]json.RawMessage{}} }

func parseObject(raw []byte) (*object, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errors.New("not a JSON object")
	}
	o := newObject()
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		k, ok := tok.(string)
		if !ok {
			return nil, errors.New("not a JSON object")
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		if _, dup := o.vals[k]; !dup {
			o.keys = append(o.keys, k)
		}
		o.vals[k] = v
	}
	if _, err := dec.Token(); err != nil { // the closing brace
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("text after the JSON object")
	}
	return o, nil
}

func (o *object) get(k string) (json.RawMessage, bool) {
	v, ok := o.vals[k]
	return v, ok
}

func (o *object) set(k string, v json.RawMessage) {
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.vals[k] = v
}

func (o *object) del(k string) {
	if _, ok := o.vals[k]; !ok {
		return
	}
	delete(o.vals, k)
	o.keys = slices.DeleteFunc(o.keys, func(s string) bool { return s == k })
}

func (o *object) encode() json.RawMessage {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(encodeJSON(k))
		b.WriteByte(':')
		b.Write(o.vals[k])
	}
	b.WriteByte('}')
	return b.Bytes()
}

// encodeJSON encodes v without escaping <, > and & (commands hold "&&").
func encodeJSON(v any) json.RawMessage {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic(err) // only strings and nomiso's own structs come here
	}
	return bytes.TrimRight(b.Bytes(), "\n")
}

func encodeArray(items []json.RawMessage) json.RawMessage {
	var b bytes.Buffer
	b.WriteByte('[')
	for i, it := range items {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(it)
	}
	b.WriteByte(']')
	return b.Bytes()
}

// hookHandler is one entry nomiso writes. No timeout: capture exits within
// 900 ms by itself, inside both tools' defaults (Codex SessionEnd 1 s,
// Claude Code SessionEnd 1.5 s), and an entry without one is the same in
// every tool version. Shell form (no "args"): Codex has no exec form, and a
// Claude Code version that ignored "args" would run nomiso without
// arguments, which exits 2, and exit 2 on Stop keeps the session going.
type hookHandler struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

type hookGroup struct {
	Hooks []hookHandler `json:"hooks"`
}

// hooksOf reads the "hooks" object of a settings file; a file that is empty
// or only white space counts as {}.
func hooksOf(orig []byte) (root, hooks *object, err error) {
	if len(bytes.TrimSpace(orig)) == 0 {
		orig = []byte("{}")
	}
	if root, err = parseObject(orig); err != nil {
		return nil, nil, fmt.Errorf("not valid JSON (%v); fix or move it, then run this again", err)
	}
	hooks = newObject()
	if raw, ok := root.get("hooks"); ok {
		if hooks, err = parseObject(raw); err != nil {
			return nil, nil, errors.New(`its "hooks" is not a JSON object`)
		}
	}
	return root, hooks, nil
}

func groupsOf(hooks *object, event string) ([]json.RawMessage, error) {
	raw, ok := hooks.get(event)
	if !ok {
		return nil, nil
	}
	var groups []json.RawMessage
	if err := json.Unmarshal(raw, &groups); err != nil {
		return nil, fmt.Errorf(`its "hooks.%s" is not an array`, event)
	}
	return groups, nil
}

// handlersOf returns a matcher group's handlers, or ok false for a group
// that is not shaped as nomiso expects (it is then left alone).
func handlersOf(group json.RawMessage) (obj *object, handlers []json.RawMessage, ok bool) {
	obj, err := parseObject(group)
	if err != nil {
		return nil, nil, false
	}
	raw, found := obj.get("hooks")
	if !found || json.Unmarshal(raw, &handlers) != nil {
		return nil, nil, false
	}
	return obj, handlers, true
}

func commandOf(handler json.RawMessage) string {
	var h hookHandler
	if json.Unmarshal(handler, &h) != nil || h.Type != "command" {
		return ""
	}
	return h.Command
}

// hookPosition finds command among an event's handlers: the matcher group's
// and the handler's index, as Codex counts them.
func hookPosition(hooks *object, event, command string) (group, handler int, found bool) {
	groups, err := groupsOf(hooks, event)
	if err != nil {
		return 0, 0, false
	}
	for g, raw := range groups {
		_, hs, ok := handlersOf(raw)
		if !ok {
			continue
		}
		for h, hr := range hs {
			if commandOf(hr) == command {
				return g, h, true
			}
		}
	}
	return 0, 0, false
}

// addHooks adds a group running command to each event that does not run it
// yet. changed is false, and out is orig, when every event already has it.
func addHooks(orig []byte, events []string, command string) (out []byte, changed bool, err error) {
	root, hooks, err := hooksOf(orig)
	if err != nil {
		return nil, false, err
	}
	for _, ev := range events {
		groups, err := groupsOf(hooks, ev)
		if err != nil {
			return nil, false, err
		}
		if _, _, found := hookPosition(hooks, ev, command); found {
			continue
		}
		groups = append(groups, encodeJSON(hookGroup{Hooks: []hookHandler{{Type: "command", Command: command}}}))
		hooks.set(ev, encodeArray(groups))
		changed = true
	}
	if !changed {
		return orig, false, nil
	}
	root.set("hooks", hooks.encode())
	out, err = render(orig, root)
	return out, err == nil, err
}

// removeHooks removes every handler running one of commands from events,
// then the groups, events and "hooks" object that leaves empty. empty says
// the file has no keys left.
func removeHooks(orig []byte, events, commands []string) (out []byte, changed, empty bool, err error) {
	root, hooks, err := hooksOf(orig)
	if err != nil {
		return nil, false, false, err
	}
	for _, ev := range events {
		groups, err := groupsOf(hooks, ev)
		if err != nil {
			return nil, false, false, err
		}
		var kept []json.RawMessage
		evChanged := false
		for _, g := range groups {
			obj, hs, ok := handlersOf(g)
			if !ok {
				kept = append(kept, g)
				continue
			}
			left := slices.DeleteFunc(slices.Clone(hs), func(h json.RawMessage) bool {
				return slices.Contains(commands, commandOf(h))
			})
			switch {
			case len(left) == len(hs):
				kept = append(kept, g)
			case len(left) > 0:
				obj.set("hooks", encodeArray(left))
				kept = append(kept, obj.encode())
				evChanged = true
			default:
				evChanged = true // the group held only nomiso's handlers
			}
		}
		if !evChanged {
			continue
		}
		changed = true
		if len(kept) == 0 {
			hooks.del(ev)
		} else {
			hooks.set(ev, encodeArray(kept))
		}
	}
	if !changed {
		return orig, false, len(root.keys) == 0, nil
	}
	if len(hooks.keys) == 0 {
		root.del("hooks")
	} else {
		root.set("hooks", hooks.encode())
	}
	out, err = render(orig, root)
	return out, err == nil, len(root.keys) == 0, err
}

// render indents root as orig was indented (two spaces for a new file) and
// ends it with a newline unless orig had none.
func render(orig []byte, root *object) ([]byte, error) {
	var compact, out bytes.Buffer
	if err := json.Compact(&compact, root.encode()); err != nil {
		return nil, err
	}
	if err := json.Indent(&out, compact.Bytes(), "", indentOf(orig)); err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(orig)) == 0 || bytes.HasSuffix(orig, []byte("\n")) {
		out.WriteByte('\n')
	}
	return out.Bytes(), nil
}

// indentOf is the white space starting the first indented line of orig.
func indentOf(orig []byte) string {
	for _, line := range bytes.Split(orig, []byte("\n"))[1:] {
		trimmed := bytes.TrimLeft(line, " \t")
		if n := len(line) - len(trimmed); n > 0 && len(trimmed) > 0 {
			return string(line[:n])
		}
	}
	return "  "
}
