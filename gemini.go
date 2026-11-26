package aiconv

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

func geminiCamel(body []byte) []byte {
	if !bytes.Contains(body, []byte("_")) {
		return body
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return body
	}
	changed := false
	v = camelKeys(v, &changed)
	if !changed {
		return body
	}
	out, err := json.Marshal(v)
	if err != nil {
		return body
	}
	return out
}

var geminiOwn = map[string]bool{
	"args": true, "response": true, "parameters": true, "parametersJsonSchema": true,
	"responseSchema": true, "responseJsonSchema": true,
}

func camelKeys(v any, changed *bool) any {
	switch t := v.(type) {
	case []any:
		for i := range t {
			t[i] = camelKeys(t[i], changed)
		}
	case map[string]any:
		for k, val := range t {
			nk := snakeToCamel(k)
			if !geminiOwn[nk] {
				val = camelKeys(val, changed)
			}
			if nk == k {
				t[k] = val
				continue
			}
			*changed = true
			delete(t, k)
			if _, both := t[nk]; !both {
				t[nk] = val
			}
		}
	}
	return v
}

func snakeToCamel(s string) string {
	parts := strings.Split(s, "_")
	for i := 1; i < len(parts); i++ {
		if p := parts[i]; p != "" {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, "")
}

var geminiBuilt = map[string]bool{
	"maxOutputTokens": true, "temperature": true, "topP": true, "topK": true,
	"stopSequences": true, "responseMimeType": true, "responseSchema": true,
	"responseJsonSchema": true, "thinkingConfig": true, "imageConfig": true,
	"candidateCount": true, "seed": true, "frequencyPenalty": true, "presencePenalty": true,
}

func decodeGeminiTurn(body []byte) (Turn, error) {
	body = geminiCamel(body)
	var g struct {
		Model             string            `json:"model"`
		Stream            bool              `json:"stream"`
		Contents          []geminiContent   `json:"contents"`
		SystemInstruction json.RawMessage   `json:"systemInstruction"`
		Tools             []json.RawMessage `json:"tools"`
		ToolConfig        json.RawMessage   `json:"toolConfig"`
		GenerationConfig  json.RawMessage   `json:"generationConfig"`
	}
	if err := json.Unmarshal(body, &g); err != nil {
		return Turn{}, fmt.Errorf("aiconv: invalid gemini request: %w", err)
	}
	if len(g.Contents) == 0 {
		return Turn{}, fmt.Errorf("aiconv: gemini request has no contents")
	}
	t := Turn{Model: g.Model, Stream: g.Stream}
	if sys := geminiPlain(g.SystemInstruction); sys != "" {
		t.Instructions = []Instruction{{Role: "system", Text: sys}}
	}
	for i, c := range g.Contents {
		role := "user"
		if c.Role == "model" || c.Role == "assistant" {
			role = "assistant"
		} else if c.Role != "" && c.Role != "user" {
			return Turn{}, fmt.Errorf("aiconv: contents[%d]: unknown role %q", i, c.Role)
		}
		t.Messages = append(t.Messages, Message{Role: role, Parts: c.parts()})
	}
	t.ToolChoice = geminiChoice(g.ToolConfig)
	t.readGeminiTools(g.Tools)
	t.readGeminiConfig(g.GenerationConfig)
	return t, nil
}

type geminiContent struct {
	Role  string       `json:"role"`
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text             string `json:"text"`
	Thought          bool   `json:"thought"`
	ThoughtSignature string `json:"thoughtSignature"`
	InlineData       *struct {
		MimeType string `json:"mimeType"`
		Data     string `json:"data"`
	} `json:"inlineData"`
	FileData *struct {
		MimeType string `json:"mimeType"`
		FileURI  string `json:"fileUri"`
	} `json:"fileData"`
	FunctionCall *struct {
		ID   string          `json:"id"`
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"functionCall"`
	ExecutableCode *struct {
		Language string `json:"language"`
		Code     string `json:"code"`
	} `json:"executableCode"`
	CodeExecutionResult *struct {
		Outcome string `json:"outcome"`
		Output  string `json:"output"`
	} `json:"codeExecutionResult"`
	FunctionResponse *struct {
		ID       string          `json:"id"`
		Name     string          `json:"name"`
		Response json.RawMessage `json:"response"`
	} `json:"functionResponse"`
}

func (c geminiContent) parts() []Part {
	var out []Part
	for _, p := range c.Parts {
		switch {
		case p.FunctionCall != nil:
			out = append(out, Part{
				Kind: ToolCall, ID: p.FunctionCall.ID, Name: strings.TrimPrefix(p.FunctionCall.Name, "default_api:"),
				Args: argsObject(p.FunctionCall.Args), Signature: p.ThoughtSignature,
			})
		case p.ExecutableCode != nil:
			lang := strings.ToLower(p.ExecutableCode.Language)
			if lang == "language_unspecified" {
				lang = ""
			}
			out = append(out, Part{Kind: Text, Text: "```" + lang + "\n" + p.ExecutableCode.Code + "\n```"})
		case p.CodeExecutionResult != nil:
			out = append(out, Part{Kind: Text, Text: "```\n" + p.CodeExecutionResult.Output + "\n```"})
		case p.FunctionResponse != nil:
			out = append(out, Part{
				Kind: ToolResult, CallID: p.FunctionResponse.ID, Name: p.FunctionResponse.Name,
				Text:    geminiResponseText(p.FunctionResponse.Response),
				IsError: geminiResponseError(p.FunctionResponse.Response),
			})
		case p.InlineData != nil:
			kind := File
			if strings.HasPrefix(p.InlineData.MimeType, "image/") || p.InlineData.MimeType == "" {
				kind = Image
			}
			out = append(out, Part{Kind: kind, MediaType: p.InlineData.MimeType, Data: p.InlineData.Data, Signature: p.ThoughtSignature})
		case p.FileData != nil:
			kind := File
			if strings.HasPrefix(p.FileData.MimeType, "image/") {
				kind = Image
			}
			out = append(out, Part{Kind: kind, MediaType: p.FileData.MimeType, URL: p.FileData.FileURI})
		case p.Thought:
			out = append(out, Part{Kind: Thinking, Text: p.Text, Signature: p.ThoughtSignature})
		default:
			if p.Text != "" || p.ThoughtSignature != "" {
				out = append(out, Part{Kind: Text, Text: p.Text, Signature: p.ThoughtSignature})
			}
		}
	}
	return out
}

func geminiResponseText(raw json.RawMessage) string {
	if s, ok := asString(raw); ok {
		return s
	}
	var o map[string]any
	if json.Unmarshal(raw, &o) != nil {
		return string(raw)
	}
	for _, k := range []string{"output", "result", "content", "error"} {
		if s, ok := o[k].(string); ok {
			return s
		}
	}
	b, _ := json.Marshal(o)
	return string(b)
}

func geminiResponseError(raw json.RawMessage) bool {
	var o struct {
		Error any `json:"error"`
	}
	_ = json.Unmarshal(raw, &o)
	return o.Error != nil
}

func geminiPlain(raw json.RawMessage) string {
	if s, ok := asString(raw); ok {
		return s
	}
	var c geminiContent
	if json.Unmarshal(raw, &c) == nil {
		return joinTextParts(c.parts())
	}
	return ""
}

func (t *Turn) readGeminiTools(raws []json.RawMessage) {
	for _, raw := range raws {
		var tool struct {
			FunctionDeclarations []struct {
				Name                 string          `json:"name"`
				Description          string          `json:"description"`
				Parameters           json.RawMessage `json:"parameters"`
				ParametersJSONSchema json.RawMessage `json:"parametersJsonSchema"`
			} `json:"functionDeclarations"`
		}
		_ = json.Unmarshal(raw, &tool)
		if len(tool.FunctionDeclarations) > 0 {
			for _, d := range tool.FunctionDeclarations {
				schema := d.ParametersJSONSchema
				if len(bytesTrim(schema)) == 0 {
					schema = d.Parameters
				}
				t.Tools = append(t.Tools, Tool{Name: d.Name, Description: d.Description, Schema: schema})
			}
			continue
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil {
			continue
		}
		if _, ok := obj["googleSearch"]; ok {
			t.WebSearch = true
			continue
		}
		t.Native.Gemini.Tools = append(t.Native.Gemini.Tools, raw)
	}
}

func geminiChoice(raw json.RawMessage) string {
	var cfg struct {
		FunctionCallingConfig *struct {
			Mode    string   `json:"mode"`
			Allowed []string `json:"allowedFunctionNames"`
		} `json:"functionCallingConfig"`
	}
	if json.Unmarshal(raw, &cfg) != nil || cfg.FunctionCallingConfig == nil {
		return ""
	}
	mode := strings.ToUpper(cfg.FunctionCallingConfig.Mode)
	switch mode {
	case "NONE":
		return "none"
	case "ANY":
		if len(cfg.FunctionCallingConfig.Allowed) == 1 {
			return "name:" + cfg.FunctionCallingConfig.Allowed[0]
		}
		return "required"
	case "AUTO":
		return "auto"
	default:
		return ""
	}
}

func (t *Turn) readGeminiConfig(raw json.RawMessage) {
	if blank(raw) {
		return
	}
	var cfg struct {
		MaxOutputTokens    int             `json:"maxOutputTokens"`
		Temperature        *float64        `json:"temperature"`
		TopP               *float64        `json:"topP"`
		TopK               *int            `json:"topK"`
		StopSequences      []string        `json:"stopSequences"`
		ResponseMimeType   string          `json:"responseMimeType"`
		ResponseSchema     json.RawMessage `json:"responseSchema"`
		ResponseJSONSchema json.RawMessage `json:"responseJsonSchema"`
		Seed               *int            `json:"seed"`
		FrequencyPenalty   *float64        `json:"frequencyPenalty"`
		PresencePenalty    *float64        `json:"presencePenalty"`
		ThinkingConfig     *struct {
			ThinkingBudget  *int   `json:"thinkingBudget"`
			ThinkingLevel   string `json:"thinkingLevel"`
			IncludeThoughts bool   `json:"includeThoughts"`
		} `json:"thinkingConfig"`
		ImageConfig json.RawMessage `json:"imageConfig"`
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return
	}
	t.MaxTokens = cfg.MaxOutputTokens
	t.Temperature, t.TopP, t.TopK = cfg.Temperature, cfg.TopP, cfg.TopK
	t.Stop, t.Seed = cfg.StopSequences, cfg.Seed
	t.FrequencyPenalty, t.PresencePenalty = cfg.FrequencyPenalty, cfg.PresencePenalty
	t.Native.Gemini.ImageConfig = cfg.ImageConfig
	schema := cfg.ResponseJSONSchema
	if len(bytesTrim(schema)) == 0 {
		schema = cfg.ResponseSchema
	}
	switch cfg.ResponseMimeType {
	case "application/json":
		if len(bytesTrim(schema)) > 0 {
			t.Format = &Format{Type: "json_schema", Name: "response", Schema: schema}
		} else {
			t.Format = &Format{Type: "json_object"}
		}
	}
	if th := cfg.ThinkingConfig; th != nil {
		if th.ThinkingBudget != nil && *th.ThinkingBudget == 0 && th.ThinkingLevel == "" {
			t.Reasoning.Off = true
		}
		if e := normEffort(th.ThinkingLevel); e != "" {
			t.Reasoning.Effort = e
			t.Reasoning.On = e != "none"
			if e == "none" {
				t.Reasoning.Off = true
			}
		} else if th.ThinkingBudget != nil && *th.ThinkingBudget > 0 {
			b := *th.ThinkingBudget
			t.Reasoning.Budget = &b
			t.Reasoning.On = true
		} else if th.IncludeThoughts {
			t.Reasoning.On = true
		}
	}
	obj, err := rawObject(raw)
	if err != nil {
		return
	}
	for k, v := range obj {
		if geminiBuilt[k] || blank(v) {
			continue
		}
		if t.Native.Gemini.GenConfig == nil {
			t.Native.Gemini.GenConfig = map[string]json.RawMessage{}
		}
		t.Native.Gemini.GenConfig[k] = v
	}
}

func encodeGeminiTurn(t Turn, opt *Options) ([]byte, error) {
	var contents []any
	for _, m := range nameResults(t.Messages) {
		parts, err := geminiParts(m.Parts, opt, true)
		if err != nil {
			return nil, err
		}
		if len(parts) == 0 {
			continue
		}
		role := "user"
		if m.Role == "assistant" {
			role = "model"
		}
		contents = append(contents, map[string]any{"role": role, "parts": parts})
	}
	if len(contents) == 0 {
		return nil, fmt.Errorf("aiconv: gemini requires contents")
	}
	out := map[string]any{"contents": contents}
	if t.Model != "" {
		out["model"] = t.Model
	}
	if sys := instructionText(t.Instructions); sys != "" {
		out["systemInstruction"] = map[string]any{"parts": []any{map[string]any{"text": sys}}}
	}
	if gen := geminiConfig(t, opt); len(gen) > 0 {
		out["generationConfig"] = gen
	}
	var tools []any
	if decls := geminiDecls(t); len(decls) > 0 {
		tools = append(tools, map[string]any{"functionDeclarations": decls})
	}
	if t.WebSearch && t.ToolChoice != "none" {
		tools = append(tools, map[string]any{"googleSearch": map[string]any{}})
	}
	for _, raw := range t.Native.Gemini.Tools {
		tools = append(tools, raw)
	}
	if len(tools) > 0 {
		out["tools"] = tools
	}
	if cfg := geminiToolConfig(t.ToolChoice); cfg != nil {
		out["toolConfig"] = cfg
	}
	return marshal(out)
}

func nameResults(ms []Message) []Message {
	ms = mergeRoles(ms)
	names := map[string]string{}
	for i, m := range ms {
		for j, p := range m.Parts {
			if p.Kind == ToolCall && p.ID != "" {
				names[p.ID] = p.Name
			}
			if p.Kind == ToolResult && p.Name == "" {
				if n := names[p.CallID]; n != "" {
					ms[i].Parts[j].Name = n
				} else {
					ms[i].Parts[j].Name = "tool"
				}
			}
		}
	}
	return ms
}

func mergeRoles(ms []Message) []Message {
	var out []Message
	for _, m := range ms {
		role := m.Role
		if role != "assistant" {
			role = "user"
		}
		if n := len(out); n > 0 && out[n-1].Role == role {
			out[n-1].Parts = append(out[n-1].Parts, m.Parts...)
			continue
		}
		out = append(out, Message{Role: role, Parts: cloneParts(m.Parts)})
	}
	return out
}

func geminiParts(parts []Part, opt *Options, request bool) ([]any, error) {
	var out []any
	for _, p := range parts {
		switch p.Kind {
		case Text:
			if p.Text == "" && p.Signature == "" {
				continue
			}
			part := map[string]any{"text": p.Text}
			if p.Signature != "" {
				part["thoughtSignature"] = p.Signature
			}
			out = append(out, part)
		case Thinking:
			if p.Text == "" {
				continue
			}
			part := map[string]any{"text": p.Text, "thought": true}
			if p.Signature != "" {
				part["thoughtSignature"] = p.Signature
			}
			out = append(out, part)
		case Search:
			out = append(out, map[string]any{"text": searchText(p)})
		case Image:
			out = append(out, geminiMedia(p, true))
		case File:
			if p.Data != "" || p.URL != "" {
				out = append(out, geminiMedia(p, false))
				break
			}
			note, err := fileNote(p, Gemini, opt)
			if err != nil {
				return nil, err
			}
			out = append(out, map[string]any{"text": note})
		case ToolCall:
			call := map[string]any{"name": p.Name, "args": argsObject(p.Args)}
			if p.ID != "" {
				call["id"] = p.ID
			}
			part := map[string]any{"functionCall": call}
			if p.Signature != "" {
				part["thoughtSignature"] = p.Signature
			}
			out = append(out, part)
		case ToolResult:
			resp := map[string]any{}
			if p.IsError {
				resp["error"] = p.Text
			} else {
				resp["output"] = p.Text
			}
			fr := map[string]any{"name": p.Name, "response": resp}
			if p.CallID != "" {
				fr["id"] = p.CallID
			}
			part := map[string]any{"functionResponse": fr}
			out = append(out, part)
			for _, im := range p.Images {
				out = append(out, geminiMedia(im, true))
			}
		}
	}
	_ = request
	return out, nil
}

func geminiMedia(p Part, image bool) map[string]any {
	mt := p.MediaType
	if mt == "" && image {
		mt = "image/png"
	}
	if p.Data != "" {
		return map[string]any{"inlineData": map[string]any{"mimeType": mt, "data": p.Data}}
	}
	return map[string]any{"fileData": map[string]any{"mimeType": mt, "fileUri": p.URL}}
}

func geminiDecls(t Turn) []any {
	if t.ToolChoice == "none" {
		return nil
	}
	var out []any
	for _, tool := range t.Tools {
		d := map[string]any{"name": tool.Name}
		if tool.Description != "" {
			d["description"] = tool.Description
		}
		if len(bytesTrim(tool.Schema)) > 0 {
			d["parametersJsonSchema"] = tool.Schema
		}
		out = append(out, d)
	}
	return out
}

func geminiToolConfig(choice string) any {
	switch choice {
	case "", "auto":
		return nil
	case "none":
		return map[string]any{"functionCallingConfig": map[string]any{"mode": "NONE"}}
	case "required":
		return map[string]any{"functionCallingConfig": map[string]any{"mode": "ANY"}}
	}
	name, ok := strings.CutPrefix(choice, "name:")
	if !ok || name == "" {
		return nil
	}
	return map[string]any{"functionCallingConfig": map[string]any{"mode": "ANY", "allowedFunctionNames": []string{name}}}
}

func geminiConfig(t Turn, opt *Options) map[string]any {
	gen := map[string]any{}
	for k, v := range t.Native.Gemini.GenConfig {
		gen[k] = v
	}
	if t.MaxTokens > 0 {
		gen["maxOutputTokens"] = t.MaxTokens
	}
	if !opt.rejectTemp() {
		if t.Temperature != nil {
			gen["temperature"] = *t.Temperature
		}
		if t.TopP != nil {
			gen["topP"] = *t.TopP
		}
	}
	if t.TopK != nil {
		gen["topK"] = *t.TopK
	}
	if len(t.Stop) > 0 {
		gen["stopSequences"] = t.Stop
	}
	if t.Seed != nil {
		gen["seed"] = *t.Seed
	}
	if t.FrequencyPenalty != nil {
		gen["frequencyPenalty"] = *t.FrequencyPenalty
	}
	if t.PresencePenalty != nil {
		gen["presencePenalty"] = *t.PresencePenalty
	}
	if t.Format != nil {
		switch t.Format.Type {
		case "json_object":
			gen["responseMimeType"] = "application/json"
		case "json_schema":
			gen["responseMimeType"] = "application/json"
			if len(bytesTrim(t.Format.Schema)) > 0 {
				gen["responseJsonSchema"] = t.Format.Schema
			}
		}
	}
	if th := geminiThinking(t.Reasoning); th != nil {
		gen["thinkingConfig"] = th
	}
	putRaw(gen, "imageConfig", t.Native.Gemini.ImageConfig)
	return gen
}

func geminiThinking(r Reasoning) map[string]any {
	if r.Off {
		return map[string]any{"thinkingBudget": 0, "includeThoughts": false}
	}
	th := map[string]any{}
	if r.Effort != "" && r.Effort != "none" {
		level := r.Effort
		if level == "xhigh" || level == "max" {
			level = "high"
		}
		th["thinkingLevel"] = level
		th["includeThoughts"] = true
		return th
	}
	if r.Budget != nil {
		th["thinkingBudget"] = *r.Budget
		th["includeThoughts"] = true
		return th
	}
	if r.On {
		th["includeThoughts"] = true
		return th
	}
	return nil
}

func decodeGeminiReply(body []byte) (Reply, error) {
	body = geminiCamel(body)
	var g struct {
		Candidates []struct {
			Content struct {
				Role  string       `json:"role"`
				Parts []geminiPart `json:"parts"`
			} `json:"content"`
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
		UsageMetadata json.RawMessage `json:"usageMetadata"`
		ModelVersion  string          `json:"modelVersion"`
		ResponseID    string          `json:"responseId"`
	}
	if err := json.Unmarshal(body, &g); err != nil {
		return Reply{}, fmt.Errorf("aiconv: invalid gemini reply: %w", err)
	}
	if len(g.Candidates) == 0 {
		return Reply{}, fmt.Errorf("aiconv: gemini reply has no candidates")
	}
	c := g.Candidates[0]
	stop := "stop"
	if c.FinishReason != "" {
		stop = stopFromGemini(c.FinishReason)
	}
	return Reply{
		ID: g.ResponseID, Model: g.ModelVersion, Parts: geminiContent{Parts: c.Content.Parts}.parts(),
		Stop: stop, Usage: usageFromGemini(g.UsageMetadata),
	}, nil
}

func encodeGeminiReply(r Reply, opt *Options) ([]byte, error) {
	parts, err := geminiParts(r.Parts, opt, false)
	if err != nil {
		return nil, err
	}
	if parts == nil {
		parts = []any{}
	}
	out := map[string]any{
		"candidates": []any{map[string]any{
			"content":      map[string]any{"role": "model", "parts": parts},
			"finishReason": stopToGemini(r.Stop),
		}},
		"usageMetadata": r.Usage.gemini(),
		"modelVersion":  r.Model,
	}
	if r.ID != "" {
		out["responseId"] = r.ID
	}
	return marshal(out)
}

type geminiDecoder struct {
	started  bool
	searched bool
}

func (d *geminiDecoder) consume(_, data string, emit func(Event) error) error {
	body := []byte(data)
	var env struct {
		Response json.RawMessage `json:"response"`
	}
	if json.Unmarshal(body, &env) == nil && !blank(env.Response) {
		body = env.Response
	}
	body = geminiCamel(body)
	reply, err := decodeGeminiReply(body)
	if err != nil {
		var doc map[string]json.RawMessage
		if json.Unmarshal(body, &doc) == nil && !blank(doc["error"]) {
			return emit(Event{Kind: evError, Text: wireText(doc["error"])})
		}
		return err
	}
	if !d.started && (reply.Model != "" || reply.ID != "") {
		d.started = true
		if err := emit(Event{Kind: evStart, ID: reply.ID, Model: reply.Model}); err != nil {
			return err
		}
	}
	toolN := 0
	for _, p := range reply.Parts {
		ev := partEvent(p)
		if p.Kind == ToolCall {
			ev.Index = toolN
			ev.HasIndex = true
			if err := emit(ev); err != nil {
				return err
			}
			ev = Event{Kind: evToolArgs, Index: toolN, HasIndex: true, Text: argsString(p.Args)}
			toolN++
		}
		if p.Kind == Text && p.Text == "" && p.Signature == "" {
			continue
		}
		if err := emit(ev); err != nil {
			return err
		}
	}
	// Grounding metadata accompanies the chunk, not the reply parts; only the
	// first one becomes a search event.
	var raw struct {
		Candidates []struct {
			FinishReason      string `json:"finishReason"`
			GroundingMetadata *struct {
				WebSearchQueries []string `json:"webSearchQueries"`
				GroundingChunks  []struct {
					Web *struct {
						URI   string `json:"uri"`
						Title string `json:"title"`
					} `json:"web"`
				} `json:"groundingChunks"`
			} `json:"groundingMetadata"`
		} `json:"candidates"`
	}
	_ = json.Unmarshal(body, &raw)
	if !d.searched && len(raw.Candidates) > 0 && raw.Candidates[0].GroundingMetadata != nil {
		gm := raw.Candidates[0].GroundingMetadata
		if len(gm.WebSearchQueries) > 0 {
			d.searched = true
			ev := Event{Kind: evSearch, Text: strings.Join(gm.WebSearchQueries, "; ")}
			for _, c := range gm.GroundingChunks {
				if c.Web != nil {
					ev.Hits = append(ev.Hits, Hit{URL: c.Web.URI, Title: c.Web.Title})
				}
			}
			if err := emit(ev); err != nil {
				return err
			}
		}
	}
	if reply.Usage != (Usage{}) {
		if err := emit(Event{Kind: evUsage, Usage: reply.Usage}); err != nil {
			return err
		}
	}
	// A chunk with finishReason STOP still has to end the reply. decodeGeminiReply
	// maps an empty finish reason and STOP both to stop, so look at the raw chunk.
	finish := ""
	if len(raw.Candidates) > 0 {
		finish = raw.Candidates[0].FinishReason
	}
	if hasCalls(reply.Parts) && (finish == "" || stopFromGemini(finish) == "stop") {
		return emit(Event{Kind: evStop, Stop: "tool"})
	}
	if finish != "" {
		return emit(Event{Kind: evStop, Stop: stopFromGemini(finish)})
	}
	return nil
}

type geminiEncoder struct {
	w       *sseW
	opt     *Options
	model   string
	id      string
	closed  bool
	usage   Usage
	stop    string
	call    *Part
	args    strings.Builder
	callIdx int
}

func newGeminiEncoder(w *sseW, opt *Options) *geminiEncoder { return &geminiEncoder{w: w, opt: opt} }

func (e *geminiEncoder) emit(ev Event) error {
	if e.closed {
		return nil
	}
	switch ev.Kind {
	case evStart:
		e.model, e.id = ev.Model, ev.ID
		e.usage.merge(ev.Usage)
	case evText:
		if ev.Text == "" && ev.Signature == "" {
			return nil
		}
		if err := e.flushCall(); err != nil {
			return err
		}
		part := map[string]any{"text": ev.Text}
		if ev.Signature != "" {
			part["thoughtSignature"] = ev.Signature
		}
		return e.chunk([]any{part}, "")
	case evThink:
		if ev.Text == "" {
			return nil
		}
		if err := e.flushCall(); err != nil {
			return err
		}
		part := map[string]any{"text": ev.Text, "thought": true}
		if ev.Signature != "" {
			part["thoughtSignature"] = ev.Signature
		}
		return e.chunk([]any{part}, "")
	case evToolStart:
		if err := e.flushCall(); err != nil {
			return err
		}
		e.call = &Part{Kind: ToolCall, ID: ev.ID, Name: ev.Name, Signature: ev.Signature}
	case evToolArgs:
		e.args.WriteString(ev.Text)
	case evImage:
		if err := e.flushCall(); err != nil {
			return err
		}
		return e.chunk([]any{geminiMedia(Part{Kind: Image, MediaType: ev.MediaType, Data: ev.Text, URL: ev.URL}, true)}, "")
	case evSearch:
		return e.emit(Event{Kind: evText, Text: searchText(Part{Text: ev.Text, Hits: ev.Hits})})
	case evUsage:
		e.usage.merge(ev.Usage)
	case evStop:
		e.stop = ev.Stop
		return e.close()
	case evError:
		e.closed = true
		return e.w.send("", map[string]any{"error": map[string]any{"message": ev.Text}})
	}
	return nil
}

func (e *geminiEncoder) flushCall() error {
	if e.call == nil {
		return nil
	}
	call := map[string]any{"name": e.call.Name, "args": argsObject(parseArgs(e.args.String()))}
	if e.call.ID != "" {
		call["id"] = e.call.ID
	} else {
		call["id"] = fmt.Sprintf("call_%d", e.callIdx)
	}
	part := map[string]any{"functionCall": call}
	if e.call.Signature != "" {
		part["thoughtSignature"] = e.call.Signature
	}
	e.call = nil
	e.args.Reset()
	e.callIdx++
	return e.chunk([]any{part}, "")
}

func (e *geminiEncoder) chunk(parts []any, finish string) error {
	e.model = e.opt.model(e.model)
	cand := map[string]any{"content": map[string]any{"role": "model", "parts": parts}}
	if finish != "" {
		cand["finishReason"] = finish
	}
	body := map[string]any{"candidates": []any{cand}, "modelVersion": e.model}
	if e.id != "" {
		body["responseId"] = e.id
	}
	return e.w.send("", body)
}

func (e *geminiEncoder) close() error {
	if e.closed {
		return nil
	}
	if err := e.flushCall(); err != nil {
		return err
	}
	e.closed = true
	if e.stop == "" {
		e.stop = "stop"
	}
	e.model = e.opt.model(e.model)
	return e.w.send("", map[string]any{
		"candidates": []any{map[string]any{
			"content":      map[string]any{"role": "model", "parts": []any{}},
			"finishReason": stopToGemini(e.stop),
		}},
		"usageMetadata": e.usage.gemini(),
		"modelVersion":  e.model,
	})
}

func (e *geminiEncoder) finish() error { return e.close() }
