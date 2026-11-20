package aiconv

import (
	"encoding/json"
	"strings"
)

// Kind is what a part of a message holds.
type Kind string

const (
	Text       Kind = "text"
	Image      Kind = "image"
	File       Kind = "file"
	ToolCall   Kind = "tool_call"
	ToolResult Kind = "tool_result"
	Thinking   Kind = "thinking"
	Search     Kind = "search"
)

// Hit is a page a web search already ran.
type Hit struct {
	Title   string
	URL     string
	Cited   string
	PageAge string
}

// Part is one block of a message.
type Part struct {
	Kind Kind
	Text string

	// Image or file.
	MediaType string
	Data      string // base64, without a data: prefix
	URL       string
	Detail    string // low, high, auto, or Responses' original

	// Tool call.
	ID   string
	Name string
	Args json.RawMessage // a JSON object

	// Tool result.
	CallID  string
	IsError bool
	Images  []Part

	// Thinking. Signature is Gemini's thoughtSignature.
	// Sealed is reasoning the source API sealed; only that API's encoder
	// writes it back, byte for byte. SealedBy is "anthropic" or "responses".
	Signature string
	Sealed    json.RawMessage
	SealedBy  string

	// Search. Text is the query.
	Hits []Hit
}

// Instruction is a system or developer text. It is not a conversation turn.
type Instruction struct {
	Role string // system or developer
	Text string
}

// Message is one user or assistant turn. Tool results are parts on a user message.
type Message struct {
	Role  string
	Parts []Part
}

// Tool is a function the model may call.
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage
	Strict      bool
}

// Reasoning is how hard the model was asked to think, and whether the
// thinking text should come back.
type Reasoning struct {
	On     bool
	Off    bool
	Effort string // none, minimal, low, medium, high, xhigh, max
	Budget *int
}

// Format is the shape asked for the answer. Nil means plain text.
type Format struct {
	Type   string // json_object or json_schema
	Name   string
	Schema json.RawMessage
	Strict bool
}

// Native holds pieces only one protocol writes back.
// Other encoders ignore the bag that is not theirs.
type Native struct {
	Responses ResponsesNative
	Anthropic AnthropicNative
	Gemini    GeminiNative
	Ollama    OllamaNative
}

// ResponsesNative is replayed only when the target is Responses.
type ResponsesNative struct {
	Include        []string
	ClientMetadata json.RawMessage
	// Text is the text object without its format, which lives on Turn.Format.
	Text json.RawMessage
}

// AnthropicNative is replayed only when the target is Anthropic.
type AnthropicNative struct {
	Metadata json.RawMessage
}

// GeminiNative is replayed only when the target is Gemini.
type GeminiNative struct {
	ImageConfig json.RawMessage
	// GenConfig holds generationConfig keys this package does not map itself.
	GenConfig map[string]json.RawMessage
	// Tools are Gemini tool objects other than googleSearch, such as urlContext.
	Tools []json.RawMessage
}

// OllamaNative is replayed only when the target is Ollama.
// Options are runner settings such as num_ctx, not the sampling fields on Turn.
type OllamaNative struct {
	Options map[string]json.RawMessage
}

// Turn is one request, whichever protocol it arrived in.
type Turn struct {
	Model            string
	Stream           bool
	Instructions     []Instruction
	Messages         []Message
	Tools            []Tool
	ToolChoice       string // "", auto, none, required, or name:<tool>
	Parallel         *bool
	MaxTokens        int
	Temperature      *float64
	TopP             *float64
	TopK             *int
	Stop             []string
	Seed             *int
	FrequencyPenalty *float64
	PresencePenalty  *float64
	Reasoning        Reasoning
	Format           *Format
	WebSearch        bool
	ServiceTier      string
	CacheKey         string
	Native           Native
}

// Usage counts tokens with the cache split out of the prompt.
// Input does not include CacheRead or CacheWrite.
// OpenAI's and Gemini's prompt totals are Input + CacheRead + CacheWrite.
// Output includes Reasoning.
type Usage struct {
	Input        int
	Output       int
	CacheRead    int
	CacheWrite   int
	CacheWrite1h int
	Reasoning    int
}

// Prompt is the prompt total OpenAI and Gemini report.
func (u Usage) Prompt() int { return u.Input + u.CacheRead + u.CacheWrite }

func (u *Usage) merge(v Usage) {
	if v.Input > 0 {
		u.Input = v.Input
	}
	if v.Output > 0 {
		u.Output = v.Output
	}
	if v.CacheRead > 0 {
		u.CacheRead = v.CacheRead
	}
	if v.CacheWrite > 0 {
		u.CacheWrite = v.CacheWrite
	}
	if v.CacheWrite1h > 0 {
		u.CacheWrite1h = v.CacheWrite1h
	}
	if v.Reasoning > 0 {
		u.Reasoning = v.Reasoning
	}
}

// Reply is one assistant answer.
type Reply struct {
	ID    string
	Model string
	Parts []Part
	// Stop is stop, length, tool, or filter.
	Stop  string
	Usage Usage
}

func (r Reasoning) active() bool {
	if r.Off {
		return false
	}
	return r.On || (r.Effort != "" && r.Effort != "none") || r.Budget != nil
}

func joinSplitCalls(ms []Message) []Message {
	out := make([]Message, 0, len(ms))
	for _, m := range ms {
		if n := len(out); n > 0 && m.Role == "assistant" && out[n-1].Role == "assistant" && hasCalls(out[n-1].Parts) {
			out[n-1].Parts = append(cloneParts(out[n-1].Parts), cloneParts(m.Parts)...)
			continue
		}
		out = append(out, Message{Role: m.Role, Parts: cloneParts(m.Parts)})
	}
	return out
}

func cloneParts(parts []Part) []Part {
	if len(parts) == 0 {
		return nil
	}
	return append([]Part(nil), parts...)
}

func hasCalls(parts []Part) bool {
	for _, p := range parts {
		if p.Kind == ToolCall {
			return true
		}
	}
	return false
}

func parseArgs(s string) json.RawMessage {
	s = strings.TrimSpace(s)
	if s == "" || s == "null" {
		return json.RawMessage(`{}`)
	}
	var inner string
	if json.Unmarshal([]byte(s), &inner) == nil {
		s = strings.TrimSpace(inner)
		if s == "" {
			return json.RawMessage(`{}`)
		}
	}
	if json.Valid([]byte(s)) && strings.HasPrefix(s, "{") {
		return json.RawMessage(s)
	}
	b, _ := json.Marshal(map[string]string{"input": s})
	return b
}

func argsObject(raw json.RawMessage) json.RawMessage {
	raw = bytesTrim(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage(`{}`)
	}
	if raw[0] == '{' {
		return raw
	}
	return parseArgs(string(raw))
}

func argsString(raw json.RawMessage) string {
	raw = argsObject(raw)
	return string(raw)
}

func normEffort(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max":
		return strings.ToLower(strings.TrimSpace(s))
	default:
		return ""
	}
}

func instructionText(ins []Instruction) string {
	var b strings.Builder
	for _, in := range ins {
		if strings.TrimSpace(in.Text) == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(in.Text)
	}
	return b.String()
}

func searchText(p Part) string {
	var b strings.Builder
	b.WriteString("[web search: ")
	b.WriteString(p.Text)
	b.WriteString("]")
	for _, h := range p.Hits {
		b.WriteByte('\n')
		b.WriteString("- ")
		if h.Title != "" {
			b.WriteString(h.Title)
		}
		if h.URL != "" {
			if h.Title != "" {
				b.WriteByte(' ')
			}
			b.WriteByte('(')
			b.WriteString(h.URL)
			b.WriteByte(')')
		}
		if h.Cited != "" {
			b.WriteString("\n  ")
			b.WriteString(h.Cited)
		}
	}
	return b.String()
}

func attachmentText(p Part) string {
	mt := p.MediaType
	if mt == "" {
		mt = "file"
	}
	if p.URL != "" {
		return "[attachment " + mt + ": " + p.URL + "]"
	}
	return "[attachment " + mt + "]"
}

// prepareTurn copies messages so encoding does not alias the caller.
func prepareTurn(t Turn, opt *Options) Turn {
	if opt != nil && opt.Model != "" {
		t.Model = opt.Model
	}
	t.Messages = joinSplitCalls(t.Messages)
	return t
}

func prepareReply(r Reply, opt *Options) Reply {
	if opt != nil && opt.Model != "" {
		r.Model = opt.Model
	}
	r.Stop = withToolStop(r.Stop, r.Parts)
	if r.Stop == "" {
		r.Stop = "stop"
	}
	return r
}
