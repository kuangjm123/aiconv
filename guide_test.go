package aiconv

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestGuideChatDeveloperFoldsIntoSystem(t *testing.T) {
	body := []byte(`{"model":"m","messages":[
		{"role":"system","content":"sys"},
		{"role":"developer","content":"dev"},
		{"role":"user","content":"hi"}
	]}`)
	anth, err := ConvertRequest(Chat, Anthropic, body, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, anth, "system", "sys\n\ndev")

	resp, err := ConvertRequest(Chat, Responses, body, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, resp, "instructions", "sys\n\ndev")
	if role, ok := dig(t, resp, "input.0.role"); ok && role == "developer" {
		t.Fatalf("developer leaked into responses input:\n%s", resp)
	}

	// Same-protocol passthrough keeps the original role.
	same, err := ConvertRequest(Chat, Chat, body, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, same, "messages.1.role", "developer")
}

func TestGuideResponsesLateDeveloperIsReminder(t *testing.T) {
	body := []byte(`{"model":"m","input":[
		{"type":"message","role":"developer","content":[{"type":"input_text","text":"first"}]},
		{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]},
		{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]},
		{"type":"message","role":"developer","content":[{"type":"input_text","text":"late"}]}
	]}`)
	out, err := ConvertRequest(Responses, Chat, body, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "messages.0.role", "system")
	eq(t, out, "messages.0.content", "first")
	eq(t, out, "messages.1.content", "hi")
	eq(t, out, "messages.2.content", "ok")
	eq(t, out, "messages.3.role", "user")
	eq(t, out, "messages.3.content", "<system-reminder>\nlate\n</system-reminder>")
}

func TestGuideNormalizesUserAndEmptyAssistant(t *testing.T) {
	body := []byte(`{"model":"m","messages":[
		{"role":"user","content":"one"},
		{"role":"user","content":"two"},
		{"role":"assistant","content":""},
		{"role":"user","content":"three"}
	]}`)
	turn := mustTurn(t, Chat, body)
	out, err := EncodeTurn(Chat, turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := dig(t, out, "messages.1"); ok {
		t.Fatalf("messages were not merged:\n%s", out)
	}
	eq(t, out, "messages.0.role", "user")
	eq(t, out, "messages.0.content", "onetwothree")
}

func TestGuideAnthropicMaxTokensAndBudget(t *testing.T) {
	chat := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	out, err := ConvertRequest(Chat, Anthropic, chat, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "max_tokens", 16384)

	capped := []byte(`{"model":"c","max_tokens":21000,"messages":[{"role":"user","content":"hi"}],
		"thinking":{"type":"enabled","budget_tokens":20000}}`)
	turn := mustTurn(t, Anthropic, capped)
	out, err = EncodeTurn(Anthropic, turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "max_tokens", 21000)
	eq(t, out, "thinking.budget_tokens", 19976)

	uncapped := []byte(`{"model":"c","messages":[{"role":"user","content":"hi"}],
		"thinking":{"type":"enabled","budget_tokens":20000}}`)
	turn = mustTurn(t, Anthropic, uncapped)
	out, err = EncodeTurn(Anthropic, turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "max_tokens", 24096)
	eq(t, out, "thinking.budget_tokens", 20000)
}

func TestGuideAnthropicThinkingHasNoTemperature(t *testing.T) {
	body := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],
		"temperature":0.2,"top_p":0.9,"reasoning_effort":"high"}`)
	out, err := ConvertRequest(Chat, Anthropic, body, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := dig(t, out, "temperature"); ok {
		t.Fatalf("temperature kept:\n%s", out)
	}
	if _, ok := dig(t, out, "top_p"); ok {
		t.Fatalf("top_p kept:\n%s", out)
	}
}

func TestGuideAnthropicJSONObjectGoesToSystem(t *testing.T) {
	body := []byte(`{"model":"m","messages":[{"role":"system","content":"sys"},{"role":"user","content":"hi"}],
		"response_format":{"type":"json_object"}}`)
	out, err := ConvertRequest(Chat, Anthropic, body, nil)
	if err != nil {
		t.Fatal(err)
	}
	sys, _ := dig(t, out, "system")
	if s, _ := sys.(string); !strings.Contains(s, jsonObjectNote) {
		t.Fatalf("json_object note missing from system: %q\n%s", s, out)
	}
	if _, ok := dig(t, out, "output_config.format"); ok {
		t.Fatalf("json_object wrote output_config.format:\n%s", out)
	}
}

func TestGuideAnthropicSpeedFast(t *testing.T) {
	body := []byte(`{"model":"c","max_tokens":10,"speed":"fast","messages":[{"role":"user","content":"hi"}]}`)
	out, err := ConvertRequest(Anthropic, Chat, body, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "service_tier", "priority")
}

func TestGuideAnthropicToolIDRoundTrip(t *testing.T) {
	chat := []byte(`{"model":"m","messages":[
		{"role":"user","content":"go"},
		{"role":"assistant","content":null,"tool_calls":[{"id":"call:1/a","type":"function","function":{"name":"f","arguments":"{}"}}]}
	]}`)
	anth, err := ConvertRequest(Chat, Anthropic, chat, nil)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := dig(t, anth, "messages.1.content.0.id")
	if s, _ := id.(string); !strings.HasPrefix(s, "mp_") {
		t.Fatalf("unsafe id was not encoded: %v\n%s", id, anth)
	}
	back, err := ConvertRequest(Anthropic, Chat, anth, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, back, "messages.1.tool_calls.0.id", "call:1/a")

	// An ID that already looks encoded round trips through a second encoding.
	raw := "mp_YWJj"
	encoded := anthOutID(raw)
	if encoded == raw {
		t.Fatalf("mp_ id was not escaped")
	}
	if anthInID(encoded) != raw {
		t.Fatalf("mp_ id round trip: %q -> %q -> %q", raw, encoded, anthInID(encoded))
	}
}

func TestGuideAnthropicEmptySchemaAndStub(t *testing.T) {
	body := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],
		"tools":[{"type":"function","function":{"name":"f"}}]}`)
	out, err := ConvertRequest(Chat, Anthropic, body, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "tools.0.input_schema.type", "object")
	eq(t, out, "tools.0.input_schema.properties", map[string]any{})

	history := []byte(`{"model":"m","messages":[
		{"role":"user","content":"go"},
		{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"lookup","arguments":"{}"}}]}
	]}`)
	out, err = ConvertRequest(Chat, Anthropic, history, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "tool_choice.type", "none")
	eq(t, out, "tools.0.name", "lookup")
}

func TestGuideGeminiThinkingBudget(t *testing.T) {
	minus := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],
		"generationConfig":{"thinkingConfig":{"thinkingBudget":-1}}}`)
	turn := mustTurn(t, Gemini, minus)
	if !turn.Reasoning.On || turn.Reasoning.Effort != "medium" {
		t.Fatalf("-1 budget: %+v", turn.Reasoning)
	}
	zero := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],
		"generationConfig":{"thinkingConfig":{"thinkingBudget":0}}}`)
	turn = mustTurn(t, Gemini, zero)
	if !turn.Reasoning.Off || turn.Reasoning.On {
		t.Fatalf("0 budget: %+v", turn.Reasoning)
	}
	positive := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],
		"generationConfig":{"thinkingConfig":{"thinkingBudget":20000}}}`)
	turn = mustTurn(t, Gemini, positive)
	if turn.Reasoning.Effort != "high" {
		t.Fatalf("positive budget effort: %+v", turn.Reasoning)
	}
}

func TestGuideGeminiWireNames(t *testing.T) {
	body := []byte(`{"contents":[
		{"role":"user","parts":[{"text":"hi"}]},
		{"role":"model","parts":[{"functionCall":{"name":"_x_1tool","args":{"q":"a"}}}]},
		{"role":"user","parts":[{"functionResponse":{"name":"_x_1tool","response":{"output":"ok"}}}]}
	],"tools":[{"functionDeclarations":[{"name":"_x_1tool"}]}]}`)
	turn := mustTurn(t, Gemini, body)
	if turn.Tools[0].Name != "1tool" {
		t.Fatalf("declaration name: %+v", turn.Tools)
	}
	if turn.Messages[1].Parts[0].Name != "1tool" || turn.Messages[2].Parts[0].Name != "1tool" {
		t.Fatalf("call/result names: %+v", turn.Messages)
	}
	out, err := EncodeTurn(Gemini, turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "tools.0.functionDeclarations.0.name", "_x_1tool")
	eq(t, out, "contents.1.parts.0.functionCall.name", "_x_1tool")
	eq(t, out, "contents.2.parts.0.functionResponse.name", "_x_1tool")
}

func TestGuideGeminiSchemaConversion(t *testing.T) {
	body := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{
		"name":"f",
		"parameters":{"type":"OBJECT","properties":{"x":{"type":"STRING","nullable":true}},
			"propertyOrdering":["x"],"example":{"x":"a"}}
	}]}]}`)
	turn := mustTurn(t, Gemini, body)
	var schema map[string]any
	if err := json.Unmarshal(turn.Tools[0].Schema, &schema); err != nil {
		t.Fatal(err)
	}
	if schema["type"] != "object" {
		t.Fatalf("type not lowercased: %s", turn.Tools[0].Schema)
	}
	if _, ok := schema["propertyOrdering"]; ok {
		t.Fatalf("propertyOrdering kept: %s", turn.Tools[0].Schema)
	}
	if _, ok := schema["example"]; ok {
		t.Fatalf("example kept: %s", turn.Tools[0].Schema)
	}
	props := schema["properties"].(map[string]any)
	x := props["x"].(map[string]any)
	if x["x-nullable"] != true {
		t.Fatalf("nullable not converted: %s", turn.Tools[0].Schema)
	}
	out, err := EncodeTurn(Gemini, turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "tools.0.functionDeclarations.0.parametersJsonSchema.type", "object")
	eq(t, out, "tools.0.functionDeclarations.0.parametersJsonSchema.properties.x.x-nullable", true)
}

func TestGuideGeminiFunctionResponseMatchesByName(t *testing.T) {
	body := []byte(`{"contents":[
		{"role":"model","parts":[{"functionCall":{"name":"lookup","args":{"q":"a"}}}]},
		{"role":"user","parts":[{"functionResponse":{"name":"lookup","response":{"output":"ok"}}}]}
	]}`)
	turn := mustTurn(t, Gemini, body)
	call := turn.Messages[0].Parts[0]
	var result Part
	for _, p := range turn.Messages[1].Parts {
		if p.Kind == ToolResult {
			result = p
		}
	}
	if call.ID == "" || result.CallID != call.ID {
		t.Fatalf("result not matched: call=%+v result=%+v", call, result)
	}
}

func TestGuideGeminiJSONMimePrefix(t *testing.T) {
	body := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],
		"generationConfig":{"responseMimeType":"application/json; charset=utf-8"}}`)
	turn := mustTurn(t, Gemini, body)
	if turn.Format == nil || turn.Format.Type != "json_object" {
		t.Fatalf("format: %+v", turn.Format)
	}
}

func TestGuideGeminiDoesNotSendThinkingUpstream(t *testing.T) {
	body := []byte(`{"model":"c","max_tokens":100,"messages":[{"role":"assistant","content":[
		{"type":"thinking","thinking":"secret","signature":"SIG"},
		{"type":"text","text":"ok"}
	]}]}`)
	turn := mustTurn(t, Anthropic, body)
	out, err := EncodeTurn(Gemini, turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out, []byte(`"thought":true`)) {
		t.Fatalf("thinking sent to gemini:\n%s", out)
	}
	if bytes.Contains(out, []byte("SIG")) {
		t.Fatalf("foreign signature sent to gemini:\n%s", out)
	}
}

func TestGuideGeminiReplyKeepsThinking(t *testing.T) {
	out, err := EncodeReply(Gemini, Reply{Parts: []Part{{Kind: Thinking, Text: "hmm"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "candidates.0.content.parts.0.thought", true)
	eq(t, out, "candidates.0.content.parts.0.text", "hmm")
}

func TestGuideGeminiNoneKeepsGoogleTools(t *testing.T) {
	body := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],
		"tools":[{"type":"function","function":{"name":"f"}}],
		"web_search_options":{},"tool_choice":"none"}`)
	out, err := ConvertRequest(Chat, Gemini, body, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "tools.0.googleSearch", map[string]any{})
	if _, ok := dig(t, out, "tools.0.functionDeclarations"); ok {
		t.Fatalf("function declarations survived none:\n%s", out)
	}
}

func TestGuideGeminiValidatedFiltersTools(t *testing.T) {
	body := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],
		"tools":[{"functionDeclarations":[{"name":"a"},{"name":"b"}]}],
		"toolConfig":{"functionCallingConfig":{"mode":"VALIDATED","allowedFunctionNames":["a"]}}}`)
	turn := mustTurn(t, Gemini, body)
	if len(turn.Tools) != 1 || turn.Tools[0].Name != "a" || turn.ToolChoice != "auto" {
		t.Fatalf("validated: tools=%+v choice=%q", turn.Tools, turn.ToolChoice)
	}
}

func TestGuideResponsesAllowedTools(t *testing.T) {
	body := []byte(`{"model":"m","input":"hi",
		"tools":[{"type":"function","name":"a"},{"type":"function","name":"b"}],
		"tool_choice":{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"b"}]}}`)
	out, err := ConvertRequest(Responses, Chat, body, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "tool_choice", "required")
	eq(t, out, "tools.0.function.name", "b")
	if _, ok := dig(t, out, "tools.1"); ok {
		t.Fatalf("disallowed tool kept:\n%s", out)
	}
}

func TestGuideResponsesCustomTool(t *testing.T) {
	body := []byte(`{"model":"m","input":[
		{"type":"custom_tool_call","call_id":"c1","name":"run","input":"hello"}
	],"tools":[{"type":"custom","name":"run","description":"free form","format":{"type":"text"}}]}`)
	turn := mustTurn(t, Responses, body)
	if len(turn.Tools) != 1 || turn.Tools[0].Name != "run" {
		t.Fatalf("custom tool: %+v", turn.Tools)
	}
	var schema map[string]any
	if err := json.Unmarshal(turn.Tools[0].Schema, &schema); err != nil {
		t.Fatal(err)
	}
	if _, ok := schema["properties"].(map[string]any)["input"]; !ok {
		t.Fatalf("custom schema: %s", turn.Tools[0].Schema)
	}
	if string(turn.Messages[0].Parts[0].Args) != `{"input":"hello"}` {
		t.Fatalf("custom args: %s", turn.Messages[0].Parts[0].Args)
	}

	chat, err := EncodeTurn(Chat, turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, chat, "tools.0.function.name", "run")
	eq(t, chat, "messages.0.tool_calls.0.function.arguments", `{"input":"hello"}`)

	resp, err := EncodeTurn(Responses, turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, resp, "input.0.type", "custom_tool_call")
	eq(t, resp, "input.0.input", "hello")
	eq(t, resp, "tools.0.type", "custom")
}

func TestGuideResponsesToolSearch(t *testing.T) {
	body := []byte(`{"model":"m","input":[
		{"type":"tool_search_call","call_id":"ts1","arguments":"{\"query\":\"docs\"}"}
	],"tools":[{"type":"tool_search","execution":"client"}]}`)
	turn := mustTurn(t, Responses, body)
	if len(turn.Tools) != 1 || turn.Tools[0].Name != "tool_search" {
		t.Fatalf("tool_search: %+v", turn.Tools)
	}
	chat, err := EncodeTurn(Chat, turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, chat, "tools.0.function.name", "tool_search")
	resp, err := EncodeTurn(Responses, turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, resp, "input.0.type", "tool_search_call")
	eq(t, resp, "tools.0.type", "tool_search")
}

func TestGuideStrictStaysWhereItWasSaid(t *testing.T) {
	fromResponses := []byte(`{"model":"m","input":"hi",
		"tools":[{"type":"function","name":"f","parameters":{"type":"object"},"strict":true}]}`)
	chat, err := ConvertRequest(Responses, Chat, fromResponses, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := dig(t, chat, "tools.0.function.strict"); ok {
		t.Fatalf("responses strict leaked to chat:\n%s", chat)
	}

	fromChat := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],
		"tools":[{"type":"function","function":{"name":"f","parameters":{"type":"object"},"strict":true}}]}`)
	resp, err := ConvertRequest(Chat, Responses, fromChat, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, resp, "tools.0.strict", true)
}

func TestGuideToolPairingRepairsBothSides(t *testing.T) {
	missing := []byte(`{"model":"m","messages":[
		{"role":"user","content":"go"},
		{"role":"assistant","content":null,"tool_calls":[{"id":"x","type":"function","function":{"name":"f","arguments":"{}"}}]}
	]}`)
	out, err := ConvertRequest(Chat, Anthropic, missing, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "messages.1.content.0.type", "tool_use")
	eq(t, out, "messages.2.content.0.type", "tool_result")
	eq(t, out, "messages.2.content.0.content", syntheticToolResult)

	orphan := []byte(`{"model":"m","messages":[
		{"role":"user","content":"hi"},
		{"role":"tool","tool_call_id":"ghost","content":"oops"}
	]}`)
	out, err = ConvertRequest(Chat, Anthropic, orphan, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out, []byte(`"tool_result"`)) {
		t.Fatalf("orphan stayed a tool_result:\n%s", out)
	}
	if !strings.Contains(string(out), orphanToolResult+"oops") {
		t.Fatalf("orphan text missing:\n%s", out)
	}
}

func TestGuideSignaturesKeepTheirSource(t *testing.T) {
	geminiText := []byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"hi","thoughtSignature":"GSIG"}]}}],"modelVersion":"g"}`)
	reply, err := DecodeReply(Gemini, geminiText)
	if err != nil {
		t.Fatal(err)
	}
	anth, err := EncodeReply(Anthropic, reply, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(anth, []byte("GSIG")) {
		t.Fatalf("gemini signature became an anthropic signature:\n%s", anth)
	}

	anthThinking := []byte(`{"id":"m","type":"message","role":"assistant","model":"c","content":[
		{"type":"thinking","thinking":"secret","signature":"ASIG"},{"type":"text","text":"ok"}
	],"stop_reason":"end_turn"}`)
	reply, err = DecodeReply(Anthropic, anthThinking)
	if err != nil {
		t.Fatal(err)
	}
	gem, err := EncodeReply(Gemini, reply, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(gem, []byte("ASIG")) {
		t.Fatalf("anthropic signature sent to gemini:\n%s", gem)
	}
	eq(t, gem, "candidates.0.content.parts.0.thought", true)
	eq(t, gem, "candidates.0.content.parts.0.text", "secret")

	geminiCall := []byte(`{"contents":[
		{"role":"model","parts":[{"functionCall":{"name":"f","args":{}},"thoughtSignature":"GSIG"}]}
	]}`)
	turn := mustTurn(t, Gemini, geminiCall)
	chat, err := EncodeTurn(Chat, turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, chat, "messages.0.tool_calls.0.extra_content.google.thought_signature", "GSIG")
	back, err := EncodeTurn(Gemini, turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	// geminiTurns prepends a user sentinel when the history starts with a
	// model turn.
	eq(t, back, "contents.1.parts.0.thoughtSignature", "GSIG")
}

func TestGuideErrorTypeSurvives(t *testing.T) {
	_, err := ConvertReply(Anthropic, Chat, []byte(`{"type":"error","error":{"type":"invalid_request_error","message":"nope"}}`), nil)
	var wire *WireError
	if !errors.As(err, &wire) || wire.Type != "invalid_request_error" || wire.Message != "nope" {
		t.Fatalf("error fields: %#v (%v)", wire, err)
	}

	var buf bytes.Buffer
	sse := sseLines(`{"type":"error","error":{"type":"invalid_request_error","message":"bad"}}`)
	err = ConvertStream(Anthropic, Chat, strings.NewReader(string(sse)), &buf, nil)
	if !errors.As(err, &wire) || wire.Type != "invalid_request_error" || buf.Len() != 0 {
		t.Fatalf("stream error: %#v buf=%q", wire, buf.String())
	}
}

func TestGuideResponsesCustomStream(t *testing.T) {
	sse := sseLines(
		`{"type":"response.created","response":{"id":"r","model":"m"}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"custom_tool_call","call_id":"c1","name":"run"}}`,
		`{"type":"response.custom_tool_call_input.delta","output_index":0,"delta":"hello"}`,
		`{"type":"response.completed","response":{"status":"completed","usage":{}}}`)
	var kinds []string
	if err := readStream(Responses, bytes.NewReader(sse), func(ev Event) error {
		if ev.Kind == evToolStart {
			kinds = append(kinds, ev.ToolKind)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(kinds) != 1 || kinds[0] != "custom" {
		t.Fatalf("custom kind: %v", kinds)
	}

	var buf bytes.Buffer
	enc := newEncoder(Responses, &buf, nil)
	for _, ev := range []Event{
		{Kind: evStart, ID: "r", Model: "m"},
		{Kind: evToolStart, ID: "c1", Name: "run", ToolKind: "custom"},
		{Kind: evToolArgs, Text: "hello"},
		{Kind: evStop, Stop: "tool"},
	} {
		if err := enc.emit(ev); err != nil {
			t.Fatal(err)
		}
	}
	out := buf.String()
	if !strings.Contains(out, `"type":"custom_tool_call"`) || !strings.Contains(out, `"input":"hello"`) {
		t.Fatalf("custom stream not restored:\n%s", out)
	}
}

func TestGuideResponsesWebAccessRoundTrip(t *testing.T) {
	body := []byte(`{"model":"m","input":"hi",
		"tools":[{"type":"web_search","external_web_access":"enabled"}]}`)
	turn := mustTurn(t, Responses, body)
	out, err := EncodeTurn(Responses, turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "tools.0.external_web_access", "enabled")
}

func TestGuideSearchShapes(t *testing.T) {
	reply := Reply{Parts: []Part{{Kind: Search, Text: "news", Hits: []Hit{{URL: "https://x", Title: "X"}}}}}

	resp, err := EncodeReply(Responses, reply, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, resp, "output.0.action.sources.0.url", "https://x")

	anth, err := EncodeReply(Anthropic, reply, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, anth, "content.0.type", "server_tool_use")
	eq(t, anth, "content.0.input.query", "news")
	eq(t, anth, "content.1.type", "web_search_tool_result")
	eq(t, anth, "content.1.content.0.url", "https://x")

	gem, err := EncodeReply(Gemini, reply, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, gem, "candidates.0.groundingMetadata.webSearchQueries.0", "news")
	eq(t, gem, "candidates.0.groundingMetadata.groundingChunks.0.web.uri", "https://x")
	if got, _ := dig(t, gem, "candidates.0.content.parts"); got != nil {
		if arr, ok := got.([]any); ok && len(arr) != 0 {
			t.Fatalf("search leaked into parts:\n%s", gem)
		}
	}
}

func TestGuideAnthropicUnsignedThinkingDirections(t *testing.T) {
	chat := []byte(`{"model":"m","messages":[{"role":"user","content":"go"},
		{"role":"assistant","content":"ok","reasoning_content":"think"}]}`)
	out, err := ConvertRequest(Chat, Anthropic, chat, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out, []byte(`"thinking":"think"`)) {
		t.Fatalf("unsigned thinking replayed into history:\n%s", out)
	}
	out, err = ConvertRequest(Chat, Anthropic, chat, &Options{AnthropicReplayThinking: true})
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "messages.1.content.0.type", "thinking")
	eq(t, out, "messages.1.content.0.thinking", "think")

	replyBody := []byte(`{"id":"c","choices":[{"message":{"role":"assistant","content":"ok","reasoning_content":"think"},"finish_reason":"stop"}]}`)
	out, err = ConvertReply(Chat, Anthropic, replyBody, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, out, "content.0.type", "thinking")
	eq(t, out, "content.0.thinking", "think")
	eq(t, out, "content.0.signature", "")
	eq(t, out, "stop_sequence", nil)
}

func TestGuideAnthropicStreamEmptyToolArgsAndThinkingStart(t *testing.T) {
	call := sseLines(
		`{"id":"c","choices":[{"delta":{"tool_calls":[{"index":0,"id":"t","type":"function","function":{"name":"f","arguments":""}}]}}]}`,
		`{"id":"c","choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
	var buf bytes.Buffer
	if err := ConvertStream(Chat, Anthropic, bytes.NewReader(call), &buf, nil); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	empty := strings.Index(out, `"partial_json":"{}"`)
	stop := strings.Index(out, `"type":"content_block_stop"`)
	if empty < 0 || stop < 0 || empty > stop {
		t.Fatalf("empty tool args not filled before stop:\n%s", out)
	}

	think := sseLines(
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"hmm","thought":true}]}}],"modelVersion":"g"}`,
		`{"candidates":[{"content":{"role":"model","parts":[]},"finishReason":"STOP"}]}`)
	buf.Reset()
	if err := ConvertStream(Gemini, Anthropic, bytes.NewReader(think), &buf, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"thinking":""`) || !strings.Contains(buf.String(), `"signature":""`) {
		t.Fatalf("thinking block start missing empty fields:\n%s", buf.String())
	}
}

func TestGuideGeminiFinishMessageRecoversCall(t *testing.T) {
	sse := sseLines(`{"candidates":[{"content":{"role":"model","parts":[]},"finishReason":"MALFORMED_FUNCTION_CALL","finishMessage":"call:default_api:lookup{\"q\":\"a\"}"}],"modelVersion":"g"}`)
	var buf bytes.Buffer
	if err := ConvertStream(Gemini, Chat, bytes.NewReader(sse), &buf, nil); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, `"name":"lookup"`) || !strings.Contains(out, `"finish_reason":"tool_calls"`) {
		t.Fatalf("finishMessage call not recovered:\n%s", out)
	}
}

func TestGuideSearchStreams(t *testing.T) {
	search := sseLines(
		`{"type":"response.created","response":{"id":"r","model":"m"}}`,
		`{"type":"response.output_item.done","item":{"type":"web_search_call","status":"completed","action":{"type":"search","query":"news","sources":[{"url":"https://x","title":"X"}]}}}`,
		`{"type":"response.completed","response":{"status":"completed","usage":{}}}`)
	var buf bytes.Buffer
	if err := ConvertStream(Responses, Anthropic, bytes.NewReader(search), &buf, nil); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, `"type":"server_tool_use"`) || !strings.Contains(out, `"type":"web_search_tool_result"`) {
		t.Fatalf("anthropic search blocks missing:\n%s", out)
	}

	buf.Reset()
	if err := ConvertStream(Responses, Gemini, bytes.NewReader(search), &buf, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"groundingMetadata"`) {
		t.Fatalf("gemini grounding missing:\n%s", buf.String())
	}
}

func TestGuideGeminiGroundingDecodes(t *testing.T) {
	body := []byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]},
		"groundingMetadata":{"webSearchQueries":["news"],"groundingChunks":[{"web":{"uri":"https://x","title":"X"}}]}}],"modelVersion":"g"}`)
	reply, err := DecodeReply(Gemini, body)
	if err != nil {
		t.Fatal(err)
	}
	var search *Part
	for i := range reply.Parts {
		if reply.Parts[i].Kind == Search {
			search = &reply.Parts[i]
		}
	}
	if search == nil || search.Text != "news" || len(search.Hits) != 1 || search.Hits[0].URL != "https://x" {
		t.Fatalf("search part: %+v", reply.Parts)
	}
}
