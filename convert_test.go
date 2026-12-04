package aiconv

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestPassthroughKeepsUnknownFields(t *testing.T) {
	body := []byte(" \n{\"model\":\"m\",\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}],\"trace\":1}\n")
	out, err := ConvertRequest(Chat, Chat, body, &Options{Model: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != strings.TrimSpace(string(body)) {
		t.Fatalf("passthrough changed the body:\n%s", out)
	}
}

func TestAnthropicSystemRoleBecomesInstruction(t *testing.T) {
	body := []byte(`{
		"model":"claude","max_tokens":16,
		"system":[{"type":"text","text":"top system"}],
		"messages":[
			{"role":"user","content":[{"type":"text","text":"hi"}]},
			{"role":"system","content":[{"type":"text","text":"environment context"}]}
		]
	}`)
	out, err := ConvertRequest(Anthropic, Chat, body, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "messages.0.role", "system")
	eq(t, out, "messages.0.content", "top system")
	eq(t, out, "messages.1.role", "system")
	eq(t, out, "messages.1.content", "environment context")
	eq(t, out, "messages.2.role", "user")
	eq(t, out, "messages.2.content", "hi")
}

func TestChatToAnthropicAndResponses(t *testing.T) {
	body := []byte(`{
		"model":"gpt-4.1","stream":false,
		"messages":[
			{"role":"system","content":"sys"},
			{"role":"developer","content":"dev"},
			{"role":"user","content":[
				{"type":"text","text":"hi"},
				{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA","detail":"low"}}
			]},
			{"role":"assistant","content":null,"reasoning_content":"think","tool_calls":[
				{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{\"q\":\"a\"}"}}
			]},
			{"role":"tool","tool_call_id":"call_1","content":"yes"}
		],
		"tools":[{"type":"function","function":{"name":"lookup","description":"d","parameters":{"type":"object"},"strict":true}}],
		"tool_choice":{"type":"function","function":{"name":"lookup"}},
		"parallel_tool_calls":false,
		"max_tokens":100,
		"temperature":0.2,
		"reasoning_effort":"high"
	}`)
	anth, err := ConvertRequest(Chat, Anthropic, body, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, anth, "system", "sys\n\ndev")
	eq(t, anth, "max_tokens", 100)
	eq(t, anth, "output_config.effort", "high")
	eq(t, anth, "messages.0.role", "user")
	eq(t, anth, "messages.0.content.1.type", "image")
	eq(t, anth, "messages.0.content.1.source.data", "AAAA")
	// Thinking requested only by effort is not replayed into Anthropic
	// history. Request-side thinking needs an Anthropic signature or an
	// explicit replay option.
	eq(t, anth, "messages.1.content.0.type", "tool_use")
	eq(t, anth, "messages.1.content.0.input.q", "a")
	eq(t, anth, "messages.2.content.0.type", "tool_result")
	eq(t, anth, "messages.2.content.0.content", "yes")
	eq(t, anth, "tool_choice.type", "tool")
	eq(t, anth, "tool_choice.name", "lookup")
	eq(t, anth, "tool_choice.disable_parallel_tool_use", true)
	eq(t, anth, "tools.0.input_schema.type", "object")
	if _, ok := dig(t, anth, "temperature"); ok {
		t.Fatalf("thinking request kept temperature:\n%s", anth)
	}
	if _, ok := dig(t, anth, "top_p"); ok {
		t.Fatalf("thinking request kept top_p:\n%s", anth)
	}
	if bytes.Contains(anth, []byte("budget_tokens")) {
		t.Fatalf("effort was turned into a made-up budget:\n%s", anth)
	}

	resp, err := ConvertRequest(Chat, Responses, body, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, resp, "instructions", "sys\n\ndev")
	if role, ok := dig(t, resp, "input.0.role"); ok && role == "developer" {
		t.Fatalf("chat developer leaked to responses:\n%s", resp)
	}
	eq(t, resp, "store", false)
	eq(t, resp, "max_output_tokens", 100)
	eq(t, resp, "reasoning.effort", "high")
	eq(t, resp, "tool_choice.name", "lookup")
}

func TestUsageRoundTrip(t *testing.T) {
	body := []byte(`{
		"id":"msg_1","type":"message","role":"assistant","model":"m",
		"content":[{"type":"text","text":"hi"}],
		"stop_reason":"end_turn",
		"usage":{
			"input_tokens":10,"output_tokens":7,
			"cache_read_input_tokens":30,"cache_creation_input_tokens":5,
			"cache_creation":{"ephemeral_5m_input_tokens":3,"ephemeral_1h_input_tokens":2},
			"output_tokens_details":{"thinking_tokens":2}
		}
	}`)
	out, err := ConvertReply(Anthropic, Chat, body, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "usage.prompt_tokens", 45)
	eq(t, out, "usage.completion_tokens", 7)
	eq(t, out, "usage.prompt_tokens_details.cached_tokens", 30)
	eq(t, out, "usage.prompt_tokens_details.cache_write_tokens", 5)
	eq(t, out, "usage.completion_tokens_details.reasoning_tokens", 2)

	gem, err := ConvertReply(Anthropic, Gemini, body, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, gem, "usageMetadata.promptTokenCount", 45)
	eq(t, gem, "usageMetadata.cachedContentTokenCount", 30)
	eq(t, gem, "usageMetadata.candidatesTokenCount", 5)
	eq(t, gem, "usageMetadata.thoughtsTokenCount", 2)

	back, err := ConvertReply(Chat, Anthropic, out, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, back, "usage.input_tokens", 10)
	eq(t, back, "usage.cache_read_input_tokens", 30)
	eq(t, back, "usage.cache_creation_input_tokens", 5)
	eq(t, back, "usage.cache_creation.ephemeral_5m_input_tokens", 5)
	eq(t, back, "usage.cache_creation.ephemeral_1h_input_tokens", 0)
	eq(t, back, "usage.output_tokens_details.thinking_tokens", 2)
	reply, err := DecodeReply(Anthropic, body)
	if err != nil {
		t.Fatal(err)
	}
	if reply.Usage.CacheWrite1h != 2 {
		t.Fatalf("1h split lost on decode: %+v", reply.Usage)
	}
	kept, err := EncodeReply(Anthropic, reply, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, kept, "usage.cache_creation.ephemeral_1h_input_tokens", 2)
	eq(t, kept, "usage.cache_creation.ephemeral_5m_input_tokens", 3)
}

func TestStopReasons(t *testing.T) {
	cases := []struct {
		from, to Protocol
		body     string
		path     string
		want     any
	}{
		{Anthropic, Chat, `{"id":"m","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"x"}],"stop_reason":"max_tokens","usage":{"output_tokens":1}}`, "choices.0.finish_reason", "length"},
		{Anthropic, Chat, `{"id":"m","type":"message","role":"assistant","model":"m","content":[{"type":"tool_use","id":"t","name":"f","input":{}}],"stop_reason":"tool_use"}`, "choices.0.finish_reason", "tool_calls"},
		{Anthropic, Chat, `{"id":"m","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"no"}],"stop_reason":"refusal"}`, "choices.0.finish_reason", "content_filter"},
		{Gemini, Chat, `{"candidates":[{"content":{"role":"model","parts":[{"text":"x"}]},"finishReason":"MAX_TOKENS"}],"modelVersion":"g"}`, "choices.0.finish_reason", "length"},
		{Gemini, Chat, `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"f","args":{}}}]},"finishReason":"STOP"}],"modelVersion":"g"}`, "choices.0.finish_reason", "tool_calls"},
		{Chat, Gemini, `{"id":"c","choices":[{"message":{"role":"assistant","content":"x"},"finish_reason":"length"}],"usage":{"completion_tokens":1}}`, "candidates.0.finishReason", "MAX_TOKENS"},
		{Chat, Ollama, `{"id":"c","choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`, "done_reason", "stop"},
	}
	for _, tc := range cases {
		out, err := ConvertReply(tc.from, tc.to, []byte(tc.body), nil)
		if err != nil {
			t.Fatalf("%s→%s: %v\n%s", tc.from, tc.to, err, tc.body)
		}
		eq(t, out, tc.path, tc.want)
	}
}

func TestStreamAndOllama(t *testing.T) {
	sse := []byte("data: {\"id\":\"chatcmpl-1\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"he\"}}]}\n\n" +
		"data: {\"id\":\"chatcmpl-1\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"llo\"}}]}\n\n" +
		"data: {\"id\":\"chatcmpl-1\",\"model\":\"m\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":1}}\n\n" +
		"data: [DONE]\n\n")
	var buf bytes.Buffer
	if err := ConvertStream(Chat, Anthropic, bytes.NewReader(sse), &buf, nil); err != nil {
		t.Fatal(err)
	}
	anth := buf.String()
	if !strings.Contains(anth, `"text":"he"`) || !strings.Contains(anth, `"text":"llo"`) || !strings.Contains(anth, "end_turn") {
		t.Fatalf("anthropic stream:\n%s", anth)
	}
	oll, err := ConvertReply(Chat, Ollama, sse, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, oll, "message.content", "hello")
	eq(t, oll, "done_reason", "stop")
	eq(t, oll, "prompt_eval_count", 3)
	eq(t, oll, "eval_count", 1)

	buf.Reset()
	if err := ConvertStream(Chat, Ollama, bytes.NewReader(sse), &buf, nil); err != nil {
		t.Fatal(err)
	}
	got, err := DecodeReply(Ollama, buf.Bytes())
	if err != nil {
		t.Fatal(err, buf.String())
	}
	if text := joinTextParts(got.Parts); text != "hello" {
		t.Fatalf("ollama stream text %q\n%s", text, buf.String())
	}
	if got.Usage.Input != 3 || got.Usage.Output != 1 {
		t.Fatalf("usage %+v", got.Usage)
	}
}

func TestOllamaIsFirstClass(t *testing.T) {
	body := []byte(`{
		"model":"qwen",
		"messages":[
			{"role":"user","content":"hi","images":["AAAA"]},
			{"role":"assistant","content":"","thinking":"hmm","tool_calls":[{"function":{"name":"lookup","arguments":{"q":"a"}}}]},
			{"role":"tool","tool_name":"lookup","content":"yes"}
		],
		"think":"high",
		"options":{"temperature":0.2,"num_predict":20,"num_ctx":4096}
	}`)
	out, err := ConvertRequest(Ollama, Anthropic, body, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "max_tokens", 20)
	eq(t, out, "output_config.effort", "high")
	eq(t, out, "messages.0.content.1.source.media_type", "image/png")
	// Unsigned Ollama thinking is not replayed into Anthropic history.
	eq(t, out, "messages.1.content.0.type", "tool_use")
	eq(t, out, "messages.1.content.0.name", "lookup")
	eq(t, out, "messages.2.content.0.content", "yes")
	// A history with a call but no declared tools gets a stub and
	// tool_choice none, which Anthropic requires.
	eq(t, out, "tool_choice.type", "none")
	eq(t, out, "tools.0.name", "lookup")
	if _, ok := dig(t, out, "temperature"); ok {
		t.Fatalf("thinking request kept temperature:\n%s", out)
	}
	if bytes.Contains(out, []byte("num_ctx")) {
		t.Fatalf("runner option leaked:\n%s", out)
	}
	back, err := EncodeTurn(Ollama, mustTurn(t, Ollama, body), nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, back, "options.num_ctx", 4096)
	eq(t, back, "options.num_predict", 20)
	eq(t, back, "think", "high")

	gen := []byte(`{"model":"q","system":"s","prompt":"hi","stream":false}`)
	chat, err := ConvertRequest(Ollama, Chat, gen, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, chat, "stream", false)
	eq(t, chat, "messages.0.role", "system")
	eq(t, chat, "messages.0.content", "s")
	eq(t, chat, "messages.1.content", "hi")
}

func TestGeminiSnakeCaseAndFormat(t *testing.T) {
	body := []byte(`{
		"model":"gemini-2","contents":[{"role":"user","parts":[{"text":"hi"},{"inline_data":{"mime_type":"image/png","data":"AAAA"}}]}],
		"generationConfig":{"max_output_tokens":12,"thinking_config":{"thinking_level":"HIGH","include_thoughts":true},"image_config":{"aspectRatio":"1:1"}},
		"tools":[{"function_declarations":[{"name":"lookup","parameters":{"type":"OBJECT"}}]},{"google_search":{}}]
	}`)
	turn := mustTurn(t, Gemini, body)
	if !turn.WebSearch || turn.MaxTokens != 12 || turn.Reasoning.Effort != "high" || !turn.Reasoning.On {
		t.Fatalf("turn %+v", turn)
	}
	if turn.Messages[0].Parts[1].Data != "AAAA" {
		t.Fatalf("image %+v", turn.Messages[0].Parts[1])
	}
	out, err := EncodeTurn(Gemini, turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "generationConfig.maxOutputTokens", 12)
	eq(t, out, "generationConfig.thinkingConfig.thinkingLevel", "high")
	eq(t, out, "generationConfig.imageConfig.aspectRatio", "1:1")
	eq(t, out, "contents.0.parts.1.inlineData.data", "AAAA")
	eq(t, out, "tools.1.googleSearch", map[string]any{})

	schema := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"response_format":{"type":"json_schema","json_schema":{"name":"ans","schema":{"type":"object","properties":{"n":{"type":"integer"}}},"strict":true}}}`)
	gem, err := ConvertRequest(Chat, Gemini, schema, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, gem, "generationConfig.responseMimeType", "application/json")
	eq(t, gem, "generationConfig.responseJsonSchema.type", "object")
	if _, ok := dig(t, gem, "stream"); ok {
		t.Fatal("gemini body should not carry stream")
	}
}

func TestSealedStaysOnItsProtocol(t *testing.T) {
	body := []byte(`{"model":"claude","max_tokens":8,"messages":[{"role":"assistant","content":[{"type":"redacted_thinking","data":"SECRET"},{"type":"text","text":"ok"}]}]}`)
	turn := mustTurn(t, Anthropic, body)
	if turn.Messages[0].Parts[0].SealedBy != "anthropic" || !bytes.Contains(turn.Messages[0].Parts[0].Sealed, []byte("SECRET")) {
		t.Fatalf("sealed %+v", turn.Messages[0].Parts[0])
	}
	back, err := EncodeTurn(Anthropic, turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(back, []byte("SECRET")) {
		t.Fatalf("sealed dropped on the way back:\n%s", back)
	}
	chat, err := EncodeTurn(Chat, turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(chat, []byte("SECRET")) {
		t.Fatalf("sealed leaked to chat:\n%s", chat)
	}
}

func TestErrorsAndMedia(t *testing.T) {
	_, err := ConvertReply(Anthropic, Chat, []byte(`{"type":"error","error":{"type":"invalid_request_error","message":"nope"}}`), nil)
	var wire *WireError
	if !errors.As(err, &wire) || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("got %v", err)
	}
	var buf bytes.Buffer
	err = ConvertStream(Chat, Anthropic, strings.NewReader("data: {\"error\":{\"message\":\"boom\"}}\n\n"), &buf, nil)
	if err == nil || buf.Len() != 0 || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err=%v buf=%q", err, buf.String())
	}
	err = ConvertStream(Chat, Chat, strings.NewReader("data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"), &buf, nil)
	if err != nil {
		t.Fatal(err)
	}

	pdf := []byte(`{"model":"claude","max_tokens":8,"messages":[{"role":"user","content":[{"type":"document","source":{"type":"base64","media_type":"application/pdf","data":"QQ=="}},{"type":"text","text":"read"}]}]}`)
	out, err := ConvertRequest(Anthropic, Chat, pdf, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "messages.0.content", "[attachment application/pdf]read")
	_, err = ConvertRequest(Anthropic, Chat, pdf, &Options{Media: MediaError})
	var rep *RepresentError
	if !errors.As(err, &rep) {
		t.Fatalf("got %v", err)
	}
	_, err = ConvertRequest(Chat, Ollama, []byte(`{"model":"q","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]}]}`), &Options{Media: MediaError})
	if !errors.As(err, &rep) {
		t.Fatalf("got %v", err)
	}
}

func TestJoinSplitCalls(t *testing.T) {
	body := []byte(`{"model":"m","messages":[
		{"role":"user","content":"go"},
		{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},
		{"role":"assistant","content":"after"},
		{"role":"user","content":[{"type":"text","text":"next"}]}
	]}`)
	turn := mustTurn(t, Chat, body)
	if len(turn.Messages) != 3 || turn.Messages[1].Parts[0].Kind != ToolCall || joinTextParts(turn.Messages[1].Parts) != "after" {
		t.Fatalf("%+v", turn.Messages)
	}
}

func TestRejectTemperatureAndNone(t *testing.T) {
	body := []byte(`{"model":"m","temperature":0.5,"top_p":0.9,"messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"f","parameters":{"type":"object"}}}],"tool_choice":"none"}`)
	out, err := ConvertRequest(Chat, Responses, body, &Options{RejectTemperature: true, Model: "other"})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "model", "other")
	eq(t, out, "tool_choice", "none")
	if _, ok := dig(t, out, "temperature"); ok {
		t.Fatalf("temperature kept:\n%s", out)
	}
	if _, ok := dig(t, out, "tools"); ok {
		t.Fatalf("tools kept with choice none:\n%s", out)
	}
}

func mustTurn(t *testing.T, p Protocol, body []byte) Turn {
	t.Helper()
	turn, err := DecodeTurn(p, body)
	if err != nil {
		t.Fatal(err)
	}
	return turn
}

func eq(t *testing.T, body []byte, path string, want any) {
	t.Helper()
	got, ok := dig(t, body, path)
	if !ok {
		t.Fatalf("%s missing in %s", path, body)
	}
	gb, _ := json.Marshal(got)
	wb, _ := json.Marshal(want)
	if string(gb) != string(wb) {
		t.Fatalf("%s: got %s want %s\n%s", path, gb, wb, body)
	}
}

func dig(t *testing.T, body []byte, path string) (any, bool) {
	t.Helper()
	var cur any
	if err := json.Unmarshal(body, &cur); err != nil {
		t.Fatal(err)
	}
	for _, p := range strings.Split(path, ".") {
		switch n := cur.(type) {
		case map[string]any:
			v, ok := n[p]
			if !ok {
				return nil, false
			}
			cur = v
		case []any:
			i := 0
			for _, r := range p {
				if r < '0' || r > '9' {
					t.Fatalf("bad index %q", p)
				}
				i = i*10 + int(r-'0')
			}
			if i < 0 || i >= len(n) {
				return nil, false
			}
			cur = n[i]
		default:
			return nil, false
		}
	}
	return cur, true
}
