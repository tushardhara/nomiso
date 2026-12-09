package cli

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/tushardhara/nomiso/internal/entrycheck"
	"github.com/tushardhara/nomiso/internal/redact"
)

// Transcripts are JSON Lines, one event per line, but neither tool documents
// them as an interface: Codex says "the transcript format isn't a stable
// interface for hooks and may change over time" (learn.chatgpt.com/docs/hooks,
// checked 10 Dec 2026), and Claude Code's hooks page only calls it
// "conversation JSON". The shapes below were observed locally on 10 Dec
// 2026 in Claude Code 2.1.x transcripts and Codex rollout files from
// November and December 2026 (field names only, nothing copied). Lines of
// any other shape are skipped, so a format change loses detail, not data
// already captured, and never breaks capture.
//
// Claude Code: {"type":"user"|"assistant", "isMeta", "isSidechain",
// "message":{"role", "content": "text" | [{"type":"text","text"},
// {"type":"tool_use","name","input"}, {"type":"tool_result","content",
// "is_error"}, {"type":"thinking"}]}}.
//
// Codex: {"type":"response_item", "payload":{"type":"message","role",
// "content":[{"type":"input_text"|"output_text","text"}]}} and payload types
// function_call (name, arguments), custom_tool_call (name, input),
// function_call_output and custom_tool_call_output (output: a string or
// [{"type":"input_text","text"}]).

// How much of each part reaches the summariser. Tool traffic is cut hard:
// the summariser needs to see that something was run and what came back,
// not whole files.
const (
	maxTextChars   = 4000
	maxToolChars   = 300
	maxResultChars = 600
)

type transcriptLine struct {
	Type        string `json:"type"`
	IsMeta      bool   `json:"isMeta"`
	IsSidechain bool   `json:"isSidechain"`
	Message     *struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Payload *struct {
		Type      string          `json:"type"`
		Role      string          `json:"role"`
		Content   json.RawMessage `json:"content"`
		Name      string          `json:"name"`
		Arguments string          `json:"arguments"`
		Input     string          `json:"input"`
		Output    json.RawMessage `json:"output"`
	} `json:"payload"`
}

type contentBlock struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Name    string          `json:"name"`
	Input   json.RawMessage `json:"input"`
	Content json.RawMessage `json:"content"`
	IsError bool            `json:"is_error"`
}

// renderTranscript turns transcript lines into short records ("User: …",
// "Assistant: …", "Ran Bash: …", "Result: …"), each redacted (PRD 10.3)
// before it is cut, so a credential is never cut in half and left
// unrecognised. It also returns how many lines were not JSON; JSON lines
// of other shapes (bookkeeping, reasoning, token counts) are left out
// silently.
func renderTranscript(body []byte) (records []string, skipped int) {
	for line := range bytes.Lines(body) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var l transcriptLine
		if json.Unmarshal(line, &l) != nil {
			skipped++
			continue
		}
		records = append(records, renderLine(l)...)
	}
	return records, skipped
}

func renderLine(l transcriptLine) []string {
	switch {
	case l.Message != nil && (l.Type == "user" || l.Type == "assistant"):
		if l.IsMeta || l.IsSidechain {
			return nil
		}
		return renderClaude(l.Message.Role, l.Message.Content)
	case l.Payload != nil && l.Type == "response_item":
		return renderCodex(l)
	}
	return nil
}

func renderClaude(role string, content json.RawMessage) []string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return said(role, s)
	}
	var blocks []contentBlock
	if json.Unmarshal(content, &blocks) != nil {
		return nil
	}
	var out []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			out = append(out, said(role, b.Text)...)
		case "tool_use":
			out = append(out, record("Ran "+b.Name+": ", scrubJSON(string(b.Input)), maxToolChars))
		case "tool_result":
			label := "Result: "
			if b.IsError {
				label = "Result (error): "
			}
			out = append(out, record(label, textOf(b.Content), maxResultChars))
		}
	}
	return out
}

func renderCodex(l transcriptLine) []string {
	p := l.Payload
	switch p.Type {
	case "message":
		if p.Role != "user" && p.Role != "assistant" {
			return nil // developer and system messages are Codex's own
		}
		t := textOf(p.Content)
		if p.Role == "user" && injected(t) {
			return nil
		}
		return said(p.Role, t)
	case "function_call":
		return []string{record("Ran "+p.Name+": ", scrubJSON(p.Arguments), maxToolChars)}
	case "custom_tool_call":
		return []string{record("Ran "+p.Name+": ", scrubJSON(p.Input), maxToolChars)}
	case "function_call_output", "custom_tool_call_output":
		return []string{record("Result: ", textOf(p.Output), maxResultChars)}
	}
	return nil
}

// injected reports a user message that Codex or Claude Code wrote, not the
// person: environment context, project instructions, slash-command echoes.
func injected(t string) bool {
	t = strings.TrimSpace(t)
	for _, p := range []string{"<environment_context", "<user_instructions", "<permissions", "# AGENTS.md",
		"<command-name>", "<command-message>", "<local-command-", "<system-reminder>", "<turn_aborted"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

func said(role, text string) []string {
	if strings.TrimSpace(text) == "" || (role == "user" && injected(text)) {
		return nil
	}
	label := "Assistant: "
	if role == "user" {
		label = "User: "
	}
	return []string{record(label, text, maxTextChars)}
}

// record redacts text, then cuts it. Redaction runs on twice the limit, so
// any credential that starts inside the kept part is whole when matched.
func record(label, text string, limit int) string {
	text = strings.TrimSpace(text)
	if n := 4 * 2 * limit; len(text) > n { // at most 4 bytes a character
		text = strings.ToValidUTF8(text[:n], "")
	}
	if cut := entrycheck.Cut(text, 2*limit); cut != text {
		// The window may end inside a credential, too short then to be
		// recognised; it ends at the last space instead.
		text = dropPartialToken(cut)
	}
	text = scrub(text)
	if cut := entrycheck.Cut(text, limit); cut != text {
		text = cut + " […]"
	}
	return label + defuse(text)
}

// transcriptTag finds the segment's own tag in transcript text, in any case
// and spacing.
var transcriptTag = regexp.MustCompile(`(?i)<\s*(/?)\s*transcript`)

// defuse keeps transcript text from forging the segment's markup
// (segmentText): the <transcript> tags are bent out of shape, and every
// line after a record's first is indented, so no line of text can start
// like a record ("User: …") or like context ("[context only, …]"). The
// summariser still reads all of the text.
func defuse(text string) string {
	text = transcriptTag.ReplaceAllString(text, "‹${1}transcript")
	return strings.ReplaceAll(text, "\n", "\n  ")
}

// textOf reads text from a string or from an array of blocks with "text".
func textOf(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []contentBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// scrub redacts text (PRD 10.3), and does it again on the text with its
// escaped quotes undone if that finds more: a credential inside an escaped
// string ({\"password\": \"…\"}, export TOKEN=\"…\") has the patterns'
// shape only unescaped. The escapes are then lost, which only the reader of
// a summary sees.
func scrub(text string) string {
	text = redact.Redact(text)
	if u := redact.Unescape(text); u != text {
		if r := redact.Redact(u); r != u {
			return r
		}
	}
	return text
}

// maxLeaf bounds each string of a tool input before it is scrubbed: a tool
// input is cut to maxToolChars once rendered, so text further into one
// string is never shown, and scrubbing a whole written file would be
// wasted.
const maxLeaf = 4096

// scrubJSON decodes a tool input (JSON, or JSON in a string as Codex sends
// arguments), scrubs every string in it with its member name for context,
// and encodes it again, compact. A secret in a JSON string has its quotes
// escaped, which the patterns do not see through; decoded, it has the
// shape they look for. Text that is not JSON is returned as it came, for
// record to scrub.
func scrubJSON(raw string) string {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil || dec.More() {
		return raw
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(scrubValue("", v)) != nil {
		return raw
	}
	return strings.TrimSpace(b.String())
}

func scrubValue(name string, v any) any {
	switch x := v.(type) {
	case string:
		return scrubMember(name, x)
	case []any:
		for i := range x {
			x[i] = scrubValue(name, x[i])
		}
	case map[string]any:
		for k, e := range x {
			x[k] = scrubValue(k, e)
		}
	}
	return v
}

// scrubMember scrubs one string of a tool input. With its member name, a
// value that is a secret only by its name ("password": "S3cret!pw9") is
// replaced whole.
func scrubMember(name, s string) string {
	if len(s) > maxLeaf {
		s = dropPartialToken(strings.ToValidUTF8(s[:maxLeaf], ""))
	}
	s = scrub(s)
	if name != "" {
		if k := redact.Kinds(`"` + name + `": "` + s + `"`); len(k) > 0 {
			return "[redacted " + k[0] + "]"
		}
	}
	return s
}

// maxPartial bounds what dropPartialToken removes: a run of non-space
// characters longer than this (minified JSON, a data blob) is not one
// credential, and losing all of it would lose the text.
const maxPartial = 256

// dropPartialToken removes the run of non-space characters at the end of a
// text that was cut, which may be the first part of a credential too short
// to be recognised; of a longer run, it removes the last maxPartial bytes.
func dropPartialToken(s string) string {
	if i := strings.LastIndexAny(s, " \t\r\n"); i >= 0 && len(s)-i-1 <= maxPartial {
		return s[:i+1]
	}
	return strings.ToValidUTF8(s[:max(0, len(s)-maxPartial)], "")
}
