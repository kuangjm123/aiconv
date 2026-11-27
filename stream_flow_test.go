package aiconv

import (
	"bytes"
	"strings"
	"testing"
)

// This file walks through the conversion flow end to end. A request or a
// complete reply decodes into Turn or Reply and encodes into the target
// protocol. A streaming reply decodes each source line into zero or more
// Event values and encodes each Event into the target stream. The same
// protocol is copied through untouched for streams, and a request that
// already parses in the target protocol is returned as-is.

func sseLines(data ...string) []byte {
	var b strings.Builder
	for _, d := range data {
		b.WriteString("data: ")
		b.WriteString(d)
		b.WriteString("\n\n")
	}
	return []byte(b.String())
}

// The example from stream-events.md: one DeepSeek chat chunk, a Claude Code
// client. The chunk decodes into start + text; the Anthropic encoder writes
// message_start, then content_block_start and content_block_delta.
func TestFlowOneChunk(t *testing.T) {
	sse := sseLines(`{"id":"chatcmpl-1","model":"deepseek-v4","choices":[{"delta":{"content":"你"}}]}`,
		`{"id":"chatcmpl-1","model":"deepseek-v4","choices":[{"delta":{},"finish_reason":"stop"}]}`)
	var buf bytes.Buffer
	if err := ConvertStream(Chat, Anthropic, bytes.NewReader(sse), &buf, nil); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		`"type":"message_start"`,
		`"type":"content_block_start"`,
		`"type":"text_delta"`,
		`"text":"你"`,
		`"type":"content_block_stop"`,
		`"stop_reason":"end_turn"`,
		`"type":"message_stop"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %s in anthropic stream:\n%s", want, out)
		}
	}
	// message_start is written only when the first real content arrives, so
	// it must come before the block events but after nothing else.
	if strings.Index(out, "message_start") > strings.Index(out, "content_block_start") {
		t.Fatalf("message_start out of order:\n%s", out)
	}
}

// A same-protocol stream is a byte copy; conversion only happens across
// protocols.
func TestFlowSameProtocolCopies(t *testing.T) {
	sse := sseLines(`{"id":"c","choices":[{"delta":{"content":"hi"}}]}`, `{"choices":[]}`)
	var buf bytes.Buffer
	if err := ConvertStream(Chat, Chat, bytes.NewReader(sse), &buf, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf.Bytes(), sse) {
		t.Fatalf("same protocol stream changed:\n%s", buf.String())
	}
}

// A streaming reply collected back into one JSON object takes the same path
// as ConvertReply: readStream feeds the collector, which folds events into
// Reply.
func TestFlowStreamCollectsToReply(t *testing.T) {
	sse := sseLines(
		`{"id":"c","model":"m","choices":[{"delta":{"content":"he"}}]}`,
		`{"id":"c","model":"m","choices":[{"delta":{"content":"llo"}}]}`,
		`{"id":"c","model":"m","choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`)
	reply, err := DecodeReply(Chat, sse)
	if err != nil {
		t.Fatal(err)
	}
	if got := joinTextParts(reply.Parts); got != "hello" {
		t.Fatalf("text %q", got)
	}
	if reply.Stop != "stop" || reply.Usage.Input != 3 || reply.Usage.Output != 2 {
		t.Fatalf("reply %+v", reply)
	}
}

// Chat text wrapped in a literal <think> tag becomes a thinking event, and
// delta.extra_content.google.thought marks its content as thinking. A tag
// split across chunks waits until it is confirmed.
func TestFlowChatThinkTags(t *testing.T) {
	sse := sseLines(
		`{"id":"c","choices":[{"delta":{"content":"<thi"}}]}`,
		`{"id":"c","choices":[{"delta":{"content":"nk>hmm"}}]}`,
		`{"id":"c","choices":[{"delta":{"content":"</think>ok"}}]}`,
		`{"id":"c","choices":[{"delta":{"extra_content":{"google":{"thought":true}},"content":"deep"}}]}`,
		`{"id":"c","choices":[{"delta":{},"finish_reason":"stop"}]}`)
	reply, err := DecodeReply(Chat, sse)
	if err != nil {
		t.Fatal(err)
	}
	var think, text string
	for _, p := range reply.Parts {
		switch p.Kind {
		case Thinking:
			think += p.Text
		case Text:
			text += p.Text
		}
	}
	if think != "hmmdeep" || text != "ok" {
		t.Fatalf("think %q text %q: %+v", think, text, reply.Parts)
	}
}

// Two tool calls whose Chat deltas interleave by index are held and emitted
// in order, so the Anthropic encoder never has to open two blocks at once.
func TestFlowInterleavedToolCalls(t *testing.T) {
	sse := sseLines(
		`{"id":"c","choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"fa","arguments":""}}]}}]}`,
		`{"id":"c","choices":[{"delta":{"tool_calls":[{"index":1,"id":"b","type":"function","function":{"name":"fb","arguments":""}}]}}]}`,
		`{"id":"c","choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"{\"y\":"}}]}}]}`,
		`{"id":"c","choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"x\":1}"}}]}}]}`,
		`{"id":"c","choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"2}"}}]}}]}`,
		`{"id":"c","choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
	var buf bytes.Buffer
	if err := ConvertStream(Chat, Anthropic, bytes.NewReader(sse), &buf, nil); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	a := strings.Index(out, `"name":"fa"`)
	b := strings.Index(out, `"name":"fb"`)
	if a < 0 || b < 0 || a > b {
		t.Fatalf("tool order wrong:\n%s", out)
	}
	argsA := strings.Index(out, `\"x\":1`)
	argsB := strings.Index(out, `\"y\":2`)
	if argsA < 0 || argsB < 0 || argsA > argsB {
		t.Fatalf("tool args wrong:\n%s", out)
	}
	if strings.Contains(out, `\"y\":`) && argsB < b {
		t.Fatalf("args leaked across calls:\n%s", out)
	}
}

// An Anthropic tool_use block whose input already arrives complete in
// content_block_start is not extended by later input_json_delta events.
func TestFlowAnthropicFullInput(t *testing.T) {
	sse := sseLines(
		`{"type":"message_start","message":{"id":"m","model":"c","usage":{"input_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t1","name":"f","input":{"x":1}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":""}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":2}}`)
	reply, err := DecodeReply(Anthropic, sse)
	if err != nil {
		t.Fatal(err)
	}
	if len(reply.Parts) != 1 || reply.Parts[0].Kind != ToolCall {
		t.Fatalf("parts %+v", reply.Parts)
	}
	if string(reply.Parts[0].Args) != `{"x":1}` {
		t.Fatalf("args %s", reply.Parts[0].Args)
	}
	if reply.Stop != "tool" {
		t.Fatalf("stop %q", reply.Stop)
	}
}

// Responses: a function call ends with finish reason tool_calls when the
// target is Chat, encrypted reasoning only writes back to Responses, and a
// failed response is an error rather than a stop.
func TestFlowResponsesEndings(t *testing.T) {
	call := sseLines(
		`{"type":"response.created","response":{"id":"r","model":"m"}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","call_id":"c1","name":"f"}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\"x\":1}"}`,
		`{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":1,"output_tokens":2}}}`)
	var buf bytes.Buffer
	if err := ConvertStream(Responses, Chat, bytes.NewReader(call), &buf, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"finish_reason":"tool_calls"`) {
		t.Fatalf("tool stop not upgraded:\n%s", buf.String())
	}

	sealed := sseLines(
		`{"type":"response.created","response":{"id":"r","model":"m"}}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"SEAL"}}`,
		`{"type":"response.output_text.delta","delta":"ok"}`,
		`{"type":"response.completed","response":{"status":"completed","usage":{}}}`)
	buf.Reset()
	if err := ConvertStream(Responses, Chat, bytes.NewReader(sealed), &buf, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "SEAL") || strings.Contains(buf.String(), "encrypted_content") {
		t.Fatalf("sealed item leaked into chat stream:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), `"content":"ok"`) {
		t.Fatalf("text lost:\n%s", buf.String())
	}

	failed := sseLines(`{"type":"response.failed","response":{"status":"failed","error":{"message":"boom"}}}`)
	buf.Reset()
	err := ConvertStream(Responses, Chat, bytes.NewReader(failed), &buf, nil)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("failed response: err %v", err)
	}
}

// Gemini: a Code Assist envelope unwraps, a function call upgrades the stop
// reason to tool, grounding metadata becomes one search event, and a
// thoughtSignature on text survives the collect path back to Gemini.
func TestFlowGemini(t *testing.T) {
	env := sseLines(
		`{"response":{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"default_api:lookup","args":{"q":"a"}}}]},"finishReason":"STOP"}],"modelVersion":"g","responseId":"r1"}}`)
	var buf bytes.Buffer
	if err := ConvertStream(Gemini, Chat, bytes.NewReader(env), &buf, nil); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, `"name":"lookup"`) || strings.Contains(out, "default_api") {
		t.Fatalf("function call wrong:\n%s", out)
	}
	if !strings.Contains(out, `"finish_reason":"tool_calls"`) {
		t.Fatalf("stop not upgraded:\n%s", out)
	}

	ground := sseLines(
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]},"groundingMetadata":{"webSearchQueries":["news today"],"groundingChunks":[{"web":{"uri":"https://x","title":"X"}}]}}],"modelVersion":"g"}`,
		`{"candidates":[{"content":{"role":"model","parts":[]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1}}`)
	buf.Reset()
	if err := ConvertStream(Gemini, Chat, bytes.NewReader(ground), &buf, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "[web search: news today]") {
		t.Fatalf("search lost:\n%s", buf.String())
	}

	signed := sseLines(
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"hi","thoughtSignature":"sig"}]}}],"modelVersion":"g"}`,
		`{"candidates":[{"content":{"role":"model","parts":[]},"finishReason":"STOP"}]}`)
	back, err := ConvertReply(Gemini, Gemini, signed, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, back, "candidates.0.content.parts.0.thoughtSignature", "sig")
}

// Anthropic redacted thinking is sealed: crossing to another protocol drops
// the seal instead of leaking the raw block.
func TestFlowSealedDoesNotLeak(t *testing.T) {
	sse := sseLines(
		`{"type":"message_start","message":{"id":"m","model":"c","usage":{"input_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"redacted_thinking","data":"SECRET"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"ok"}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`)
	var buf bytes.Buffer
	if err := ConvertStream(Anthropic, Chat, bytes.NewReader(sse), &buf, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "SECRET") {
		t.Fatalf("sealed block leaked:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), `"content":"ok"`) {
		t.Fatalf("text lost:\n%s", buf.String())
	}
}
