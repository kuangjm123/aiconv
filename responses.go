package aiconv

import (
	"encoding/json"
	"fmt"
	"strings"
)

type respItem struct {
	Type      string          `json:"type"`
	Role      string          `json:"role"`
	Content   json.RawMessage `json:"content"`
	CallID    string          `json:"call_id"`
	Name      string          `json:"name"`
	Arguments string          `json:"arguments"`
	Output    json.RawMessage `json:"output"`
	Summary   json.RawMessage `json:"summary"`
	Encrypted string          `json:"encrypted_content"`
	Status    string          `json:"status"`
	ID        string          `json:"id"`
	Action    json.RawMessage `json:"action"`
}

func decodeResponsesTurn(body []byte) (Turn, error) {
	var c struct {
		Model           string            `json:"model"`
		Instructions    json.RawMessage   `json:"instructions"`
		Input           json.RawMessage   `json:"input"`
		Tools           []json.RawMessage `json:"tools"`
		ToolChoice      json.RawMessage   `json:"tool_choice"`
		MaxOutputTokens int               `json:"max_output_tokens"`
		Temperature     *float64          `json:"temperature"`
		TopP            *float64          `json:"top_p"`
		Stream          bool              `json:"stream"`
		Reasoning       json.RawMessage   `json:"reasoning"`
		Text            json.RawMessage   `json:"text"`
		ServiceTier     string            `json:"service_tier"`
		PromptCacheKey  string            `json:"prompt_cache_key"`
		Include         []string          `json:"include"`
		ClientMetadata  json.RawMessage   `json:"client_metadata"`
		Parallel        *bool             `json:"parallel_tool_calls"`
	}
	if err := json.Unmarshal(body, &c); err != nil {
		return Turn{}, fmt.Errorf("aiconv: invalid responses request: %w", err)
	}
	t := Turn{
		Model: c.Model, Stream: c.Stream, MaxTokens: c.MaxOutputTokens,
		Temperature: c.Temperature, TopP: c.TopP, ServiceTier: c.ServiceTier,
		CacheKey: c.PromptCacheKey, Parallel: c.Parallel,
		ToolChoice: decodeToolChoice(c.ToolChoice),
		Native:     Native{Responses: ResponsesNative{Include: c.Include, ClientMetadata: c.ClientMetadata}},
	}
	if s, ok := asString(c.Instructions); ok && s != "" {
		t.Instructions = append(t.Instructions, Instruction{Role: "system", Text: s})
	}
	t.Format, t.Native.Responses.Text = decodeResponsesFormat(c.Text)
	t.Reasoning = decodeResponsesReasoning(c.Reasoning)
	if err := t.addResponsesInput(c.Input); err != nil {
		return Turn{}, err
	}
	for _, raw := range c.Tools {
		var tool struct {
			Type        string          `json:"type"`
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
			Strict      bool            `json:"strict"`
		}
		if json.Unmarshal(raw, &tool) != nil {
			continue
		}
		if strings.HasPrefix(tool.Type, "web_search") {
			t.WebSearch = true
			continue
		}
		if tool.Type != "" && tool.Type != "function" {
			continue
		}
		if tool.Name == "" {
			continue
		}
		t.Tools = append(t.Tools, Tool{Name: tool.Name, Description: tool.Description, Schema: tool.Parameters, Strict: tool.Strict})
	}
	return t, nil
}

func (t *Turn) addResponsesInput(raw json.RawMessage) error {
	if blank(raw) {
		return fmt.Errorf("aiconv: responses request has no input")
	}
	if s, ok := asString(raw); ok {
		t.Messages = append(t.Messages, Message{Role: "user", Parts: []Part{{Kind: Text, Text: s}}})
		return nil
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return fmt.Errorf("aiconv: responses input must be a string or an array")
	}
	var cur *Message
	flush := func() {
		if cur != nil && len(cur.Parts) > 0 {
			t.Messages = append(t.Messages, *cur)
		}
		cur = nil
	}
	add := func(role string, parts ...Part) {
		if len(parts) == 0 {
			return
		}
		if cur != nil && cur.Role != role {
			flush()
		}
		if cur == nil {
			cur = &Message{Role: role}
		}
		cur.Parts = append(cur.Parts, parts...)
	}
	for i, raw := range items {
		if s, ok := asString(raw); ok {
			add("user", Part{Kind: Text, Text: s})
			continue
		}
		var item respItem
		if err := json.Unmarshal(raw, &item); err != nil {
			return fmt.Errorf("aiconv: input[%d]: %w", i, err)
		}
		typ := item.Type
		if typ == "" && item.Role != "" {
			typ = "message"
		}
		switch typ {
		case "message":
			role := strings.ToLower(item.Role)
			switch role {
			case "system", "developer":
				flush()
				t.Instructions = append(t.Instructions, Instruction{Role: role, Text: responseText(item.Content)})
			case "assistant":
				add("assistant", responseContent(item.Content, true)...)
			default:
				add("user", responseContent(item.Content, false)...)
			}
		case "reasoning":
			add("assistant", responseReasoning(raw, item))
		case "function_call", "custom_tool_call":
			add("assistant", Part{Kind: ToolCall, ID: item.CallID, Name: item.Name, Args: parseArgs(item.Arguments)})
		case "function_call_output", "custom_tool_call_output":
			text, images := responseOutput(item.Output)
			add("user", Part{Kind: ToolResult, CallID: item.CallID, Text: text, Images: images})
		case "web_search_call":
			add("assistant", responseSearch(item))
		default:
			return fmt.Errorf("aiconv: input[%d]: unknown item %q", i, item.Type)
		}
	}
	flush()
	return nil
}

func responseText(raw json.RawMessage) string {
	if s, ok := asString(raw); ok {
		return s
	}
	var b strings.Builder
	for _, p := range responseContent(raw, false) {
		if p.Kind == Text {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

func responseContent(raw json.RawMessage, assistant bool) []Part {
	if blank(raw) {
		return nil
	}
	if s, ok := asString(raw); ok {
		if s == "" {
			return nil
		}
		return []Part{{Kind: Text, Text: s}}
	}
	var blocks []map[string]json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil {
		return nil
	}
	var parts []Part
	for _, b := range blocks {
		typ, _ := asString(b["type"])
		switch typ {
		case "input_text", "output_text", "text", "refusal":
			if s, ok := asString(b["text"]); ok && s != "" {
				parts = append(parts, Part{Kind: Text, Text: s})
			}
		case "input_image", "output_image":
			url, _ := asString(b["image_url"])
			detail, _ := asString(b["detail"])
			parts = append(parts, imagePartFromURL(url, detail))
		case "input_file":
			parts = append(parts, responseFile(b))
		default:
			if s, ok := asString(b["text"]); ok && s != "" {
				parts = append(parts, Part{Kind: Text, Text: s})
			}
		}
	}
	_ = assistant
	return parts
}

func responseFile(b map[string]json.RawMessage) Part {
	fileData, _ := asString(b["file_data"])
	filename, _ := asString(b["filename"])
	p := Part{Kind: File, Name: filename}
	if media, data, ok := splitDataURL(fileData); ok {
		p.MediaType = media
		p.Data = data
		return p
	}
	if id, ok := asString(b["file_id"]); ok {
		p.URL = id
	}
	return p
}

func responseReasoning(raw json.RawMessage, item respItem) Part {
	p := Part{Kind: Thinking, Text: firstText(item.Summary, item.Content)}
	if item.Encrypted != "" {
		p.Sealed = raw
		p.SealedBy = "responses"
	}
	return p
}

func responseOutput(raw json.RawMessage) (string, []Part) {
	if s, ok := asString(raw); ok {
		return s, nil
	}
	parts := responseContent(raw, false)
	var b strings.Builder
	var images []Part
	for _, p := range parts {
		if p.Kind == Image {
			images = append(images, p)
		} else if p.Kind == Text {
			b.WriteString(p.Text)
		}
	}
	return b.String(), images
}

func responseSearch(item respItem) Part {
	var action struct {
		Query   string `json:"query"`
		Sources []struct {
			URL   string `json:"url"`
			Title string `json:"title"`
		} `json:"sources"`
	}
	_ = json.Unmarshal(item.Action, &action)
	p := Part{Kind: Search, Text: action.Query}
	for _, s := range action.Sources {
		p.Hits = append(p.Hits, Hit{URL: s.URL, Title: s.Title})
	}
	return p
}

func decodeResponsesFormat(raw json.RawMessage) (*Format, json.RawMessage) {
	if blank(raw) {
		return nil, nil
	}
	var text struct {
		Format json.RawMessage `json:"format"`
	}
	if json.Unmarshal(raw, &text) != nil {
		return nil, nil
	}
	rest := dropKey(raw, "format")
	if blank(text.Format) {
		return nil, rest
	}
	var f struct {
		Type   string          `json:"type"`
		Name   string          `json:"name"`
		Schema json.RawMessage `json:"schema"`
		Strict bool            `json:"strict"`
	}
	if json.Unmarshal(text.Format, &f) != nil {
		return nil, rest
	}
	switch f.Type {
	case "json_object":
		return &Format{Type: "json_object"}, rest
	case "json_schema":
		return &Format{Type: "json_schema", Name: f.Name, Schema: f.Schema, Strict: f.Strict}, rest
	default:
		return nil, rest
	}
}

func decodeResponsesReasoning(raw json.RawMessage) Reasoning {
	if blank(raw) {
		return Reasoning{}
	}
	var o struct {
		Effort string `json:"effort"`
	}
	_ = json.Unmarshal(raw, &o)
	if strings.EqualFold(o.Effort, "none") {
		return Reasoning{Off: true, Effort: "none"}
	}
	if e := normEffort(o.Effort); e != "" {
		return Reasoning{On: true, Effort: e}
	}
	return Reasoning{On: true}
}

func encodeResponsesTurn(t Turn, opt *Options) ([]byte, error) {
	var input []any
	for _, in := range t.Instructions {
		if in.Role == "developer" {
			input = append(input, map[string]any{
				"type": "message", "role": "developer",
				"content": []any{map[string]any{"type": "input_text", "text": in.Text}},
			})
			continue
		}
	}
	var system []string
	for _, in := range t.Instructions {
		if in.Role != "developer" && strings.TrimSpace(in.Text) != "" {
			system = append(system, in.Text)
		}
	}
	for _, m := range t.Messages {
		items, err := responsesItems(m, opt)
		if err != nil {
			return nil, err
		}
		input = append(input, items...)
	}
	if input == nil {
		input = []any{}
	}
	out := map[string]any{"model": t.Model, "input": input, "stream": t.Stream, "store": false}
	if s := strings.Join(system, "\n\n"); s != "" {
		out["instructions"] = s
	}
	if t.MaxTokens > 0 {
		out["max_output_tokens"] = t.MaxTokens
	}
	if !opt.rejectTemp() {
		if t.Temperature != nil {
			out["temperature"] = *t.Temperature
		}
		if t.TopP != nil {
			out["top_p"] = *t.TopP
		}
	}
	if t.ServiceTier != "" {
		out["service_tier"] = t.ServiceTier
	}
	if t.CacheKey != "" {
		out["prompt_cache_key"] = t.CacheKey
	}
	if t.Parallel != nil {
		out["parallel_tool_calls"] = *t.Parallel
	}
	if len(t.Native.Responses.Include) > 0 {
		out["include"] = t.Native.Responses.Include
	}
	putRaw(out, "client_metadata", t.Native.Responses.ClientMetadata)
	if text := responsesText(t); text != nil {
		out["text"] = text
	}
	if t.Reasoning.Off {
		out["reasoning"] = map[string]any{"effort": "none"}
	} else if t.Reasoning.Effort != "" && t.Reasoning.Effort != "none" {
		out["reasoning"] = map[string]any{"effort": t.Reasoning.Effort, "summary": "auto"}
	} else if t.Reasoning.On {
		out["reasoning"] = map[string]any{"summary": "auto"}
	}
	tools := responsesTools(t)
	if t.ToolChoice == "none" {
		out["tool_choice"] = "none"
	} else if len(tools) > 0 || t.WebSearch {
		if len(tools) > 0 {
			out["tools"] = tools
		}
		if c := responsesChoice(t.ToolChoice); c != nil {
			out["tool_choice"] = c
		}
	}
	return marshal(out)
}

func responsesTools(t Turn) []any {
	if t.ToolChoice == "none" {
		return nil
	}
	var out []any
	for _, tool := range t.Tools {
		item := map[string]any{"type": "function", "name": tool.Name, "description": tool.Description}
		if len(bytesTrim(tool.Schema)) > 0 {
			item["parameters"] = tool.Schema
		}
		if tool.Strict {
			item["strict"] = true
		}
		out = append(out, item)
	}
	if t.WebSearch {
		out = append(out, map[string]any{"type": "web_search"})
	}
	return out
}

func responsesChoice(choice string) any {
	switch choice {
	case "", "auto":
		return nil
	case "none":
		return "none"
	case "required":
		return "required"
	}
	if name, ok := strings.CutPrefix(choice, "name:"); ok && name != "" {
		return map[string]any{"type": "function", "name": name}
	}
	return nil
}

func responsesText(t Turn) map[string]any {
	var text map[string]any
	if !blank(t.Native.Responses.Text) {
		_ = json.Unmarshal(t.Native.Responses.Text, &text)
	}
	if text == nil {
		text = map[string]any{}
	}
	if t.Format != nil {
		switch t.Format.Type {
		case "json_object":
			text["format"] = map[string]any{"type": "json_object"}
		case "json_schema":
			name := t.Format.Name
			if name == "" {
				name = "response"
			}
			f := map[string]any{"type": "json_schema", "name": name, "schema": t.Format.Schema}
			if t.Format.Strict {
				f["strict"] = true
			}
			text["format"] = f
		}
	}
	if len(text) == 0 {
		return nil
	}
	return text
}

func responsesItems(m Message, opt *Options) ([]any, error) {
	role := m.Role
	if role != "assistant" {
		role = "user"
	}
	var items []any
	var content []any
	flush := func() {
		if len(content) == 0 {
			return
		}
		items = append(items, map[string]any{"type": "message", "role": role, "content": content})
		content = nil
	}
	textType := "input_text"
	if role == "assistant" {
		textType = "output_text"
	}
	for _, p := range m.Parts {
		switch p.Kind {
		case Text:
			if p.Text != "" {
				content = append(content, map[string]any{"type": textType, "text": p.Text})
			}
		case Search:
			flush()
			items = append(items, map[string]any{
				"type": "web_search_call", "status": "completed",
				"action": map[string]any{"type": "search", "query": p.Text},
			})
			if note := searchText(p); role == "assistant" {
				content = append(content, map[string]any{"type": "output_text", "text": note})
			}
		case Image:
			if role == "assistant" {
				content = append(content, map[string]any{"type": "output_text", "text": imageFallback(Event{Text: p.Data, MediaType: p.MediaType, URL: p.URL})})
				break
			}
			content = append(content, map[string]any{
				"type": "input_image", "detail": responsesDetail(p.Detail),
				"image_url": dataURL(mediaOr(p.MediaType, "image/png"), p.Data, p.URL),
			})
		case File:
			if role != "assistant" && p.Data != "" && (p.MediaType == "" || p.MediaType == "application/pdf" || strings.HasPrefix(p.MediaType, "application/pdf")) {
				name := p.Name
				if name == "" {
					name = "document.pdf"
				}
				content = append(content, map[string]any{
					"type": "input_file", "filename": name,
					"file_data": dataURL(mediaOr(p.MediaType, "application/pdf"), p.Data, ""),
				})
				break
			}
			note, err := fileNote(p, Responses, opt)
			if err != nil {
				return nil, err
			}
			content = append(content, map[string]any{"type": textType, "text": note})
		case Thinking:
			flush()
			if p.SealedBy == "responses" && len(p.Sealed) > 0 {
				items = append(items, p.Sealed)
				break
			}
			if p.Text != "" {
				items = append(items, map[string]any{
					"type": "reasoning", "summary": []any{map[string]any{"type": "summary_text", "text": p.Text}},
				})
			}
		case ToolCall:
			flush()
			items = append(items, map[string]any{
				"type": "function_call", "call_id": callID(p.ID), "name": p.Name, "arguments": argsString(p.Args),
			})
		case ToolResult:
			flush()
			var output any = p.Text
			if len(p.Images) > 0 {
				var blocks []any
				if strings.TrimSpace(p.Text) != "" {
					blocks = append(blocks, map[string]any{"type": "input_text", "text": p.Text})
				}
				for _, im := range p.Images {
					blocks = append(blocks, map[string]any{
						"type": "input_image", "detail": responsesDetail(im.Detail),
						"image_url": dataURL(mediaOr(im.MediaType, "image/png"), im.Data, im.URL),
					})
				}
				output = blocks
			}
			items = append(items, map[string]any{"type": "function_call_output", "call_id": callID(p.CallID), "output": output})
		}
	}
	flush()
	return items, nil
}

func decodeResponsesReply(body []byte) (Reply, error) {
	var c struct {
		ID         string          `json:"id"`
		Model      string          `json:"model"`
		Status     string          `json:"status"`
		Output     json.RawMessage `json:"output"`
		Usage      json.RawMessage `json:"usage"`
		Error      json.RawMessage `json:"error"`
		Incomplete *struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
	}
	if err := json.Unmarshal(body, &c); err != nil {
		return Reply{}, fmt.Errorf("aiconv: invalid responses reply: %w", err)
	}
	if !blank(c.Error) && blank(c.Output) {
		return Reply{}, wireMessage(Responses, c.Error)
	}
	var turn Turn
	if err := turn.addResponsesInput(c.Output); err != nil {
		return Reply{}, err
	}
	var parts []Part
	for _, m := range turn.Messages {
		parts = append(parts, m.Parts...)
	}
	reason := ""
	if c.Incomplete != nil {
		reason = c.Incomplete.Reason
	}
	return Reply{ID: c.ID, Model: c.Model, Parts: parts, Stop: responsesStop(c.Status, reason), Usage: usageFromResponses(c.Usage)}, nil
}

func encodeResponsesReply(r Reply, opt *Options) ([]byte, error) {
	items, err := responsesItems(Message{Role: "assistant", Parts: r.Parts}, opt)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []any{}
	}
	status, reason := "completed", ""
	switch r.Stop {
	case "length":
		status, reason = "incomplete", "max_output_tokens"
	case "filter":
		status, reason = "incomplete", "content_filter"
	}
	id := r.ID
	if id == "" {
		id = "resp_" + newID()
	}
	out := map[string]any{
		"id": id, "object": "response", "status": status, "model": r.Model,
		"output": items, "usage": r.Usage.responses(),
	}
	if reason != "" {
		out["incomplete_details"] = map[string]any{"reason": reason}
	}
	return marshal(out)
}

type respDecoder struct {
	started bool
	saw     bool
	hasCall bool
	init    bool
	live    int
	pend    map[int]*respPend
	order   []int
}

// respPend is a function call whose deltas arrived before its turn; its
// start and arguments wait until the call before it has finished.
type respPend struct {
	id, name string
	args     strings.Builder
}

func (d *respDecoder) consume(event, data string, emit func(Event) error) error {
	var ev struct {
		Type        string          `json:"type"`
		Delta       string          `json:"delta"`
		Arguments   string          `json:"arguments"`
		Response    json.RawMessage `json:"response"`
		Item        respItem        `json:"item"`
		Error       json.RawMessage `json:"error"`
		ItemID      string          `json:"item_id"`
		OutputIndex int             `json:"output_index"`
	}
	if err := json.Unmarshal([]byte(data), &ev); err != nil {
		return fmt.Errorf("aiconv: invalid responses event: %w", err)
	}
	typ := ev.Type
	if typ == "" {
		typ = event
	}
	if typ == "error" || !blank(ev.Error) {
		return emit(Event{Kind: evError, Text: wireText(ev.Error)})
	}
	if !d.init {
		d.init = true
		d.live = -1
	}
	switch {
	case typ == "response.created" || typ == "response.in_progress":
		var head struct {
			ID    string `json:"id"`
			Model string `json:"model"`
		}
		_ = json.Unmarshal(ev.Response, &head)
		if !d.started {
			d.started = true
			return emit(Event{Kind: evStart, ID: head.ID, Model: head.Model})
		}
	case typ == "response.output_text.delta" || typ == "response.refusal.delta":
		d.saw = true
		if err := d.flushPend(emit); err != nil {
			return err
		}
		return emit(Event{Kind: evText, Text: ev.Delta})
	case typ == "response.reasoning_summary_text.delta" || typ == "response.reasoning_text.delta":
		d.saw = true
		if err := d.flushPend(emit); err != nil {
			return err
		}
		return emit(Event{Kind: evThink, Text: ev.Delta})
	case typ == "response.output_item.added" && (ev.Item.Type == "reasoning"):
		return emit(Event{Kind: evThinkStart, ID: ev.Item.ID})
	case typ == "response.output_item.added" && (ev.Item.Type == "function_call" || ev.Item.Type == "custom_tool_call"):
		d.saw = true
		d.hasCall = true
		if d.live == -1 {
			d.live = ev.OutputIndex
			return emit(Event{Kind: evToolStart, Index: ev.OutputIndex, HasIndex: true, ID: ev.Item.CallID, Name: ev.Item.Name})
		}
		d.holdCall(ev.OutputIndex, ev.Item.CallID, ev.Item.Name)
	case typ == "response.function_call_arguments.delta":
		d.saw = true
		if ev.OutputIndex == d.live {
			return emit(Event{Kind: evToolArgs, Index: ev.OutputIndex, HasIndex: true, Text: ev.Delta})
		}
		d.holdCall(ev.OutputIndex, "", "").args.WriteString(ev.Delta)
	case typ == "response.function_call_arguments.done":
		if ev.OutputIndex != d.live && ev.Arguments != "" {
			p := d.holdCall(ev.OutputIndex, "", "")
			if p.args.Len() == 0 {
				p.args.WriteString(ev.Arguments)
			}
		}
	case typ == "response.output_item.done" && ev.Item.Type == "web_search_call":
		d.saw = true
		p := responseSearch(ev.Item)
		return emit(Event{Kind: evSearch, Text: p.Text, Hits: p.Hits})
	case typ == "response.output_item.done" && ev.Item.Type == "reasoning" && ev.Item.Encrypted != "":
		var holder struct {
			Item json.RawMessage `json:"item"`
		}
		_ = json.Unmarshal([]byte(data), &holder)
		return emit(Event{Kind: evThink, Sealed: holder.Item, SealedBy: "responses"})
	case typ == "response.completed" || typ == "response.incomplete" || typ == "response.failed":
		if !d.saw && !blank(ev.Response) {
			var status struct {
				Status string          `json:"status"`
				Error  json.RawMessage `json:"error"`
			}
			_ = json.Unmarshal(ev.Response, &status)
			if status.Status == "failed" {
				text := wireText(status.Error)
				if text == "" {
					text = "response failed"
				}
				return emit(Event{Kind: evError, Text: text})
			}
			reply, err := decodeResponsesReply(ev.Response)
			if err != nil {
				return err
			}
			if !d.started {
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
				if err := emit(ev); err != nil {
					return err
				}
			}
			if err := emit(Event{Kind: evUsage, Usage: reply.Usage}); err != nil {
				return err
			}
			return emit(Event{Kind: evStop, Stop: reply.Stop})
		}
		var head struct {
			Status     string          `json:"status"`
			Usage      json.RawMessage `json:"usage"`
			Error      json.RawMessage `json:"error"`
			Incomplete *struct {
				Reason string `json:"reason"`
			} `json:"incomplete_details"`
		}
		_ = json.Unmarshal(ev.Response, &head)
		if head.Status == "failed" {
			text := wireText(head.Error)
			if text == "" {
				text = "response failed"
			}
			return emit(Event{Kind: evError, Text: text})
		}
		if err := d.flushPend(emit); err != nil {
			return err
		}
		reason := ""
		if head.Incomplete != nil {
			reason = head.Incomplete.Reason
		}
		if err := emit(Event{Kind: evUsage, Usage: usageFromResponses(head.Usage)}); err != nil {
			return err
		}
		stop := responsesStop(head.Status, reason)
		if stop == "stop" && d.hasCall {
			stop = "tool"
		}
		return emit(Event{Kind: evStop, Stop: stop})
	}
	return nil
}

func (d *respDecoder) holdCall(idx int, id, name string) *respPend {
	if d.pend == nil {
		d.pend = map[int]*respPend{}
	}
	p := d.pend[idx]
	if p == nil {
		p = &respPend{}
		d.pend[idx] = p
		d.order = append(d.order, idx)
	}
	if id != "" {
		p.id = id
	}
	if name != "" {
		p.name = name
	}
	return p
}

func (d *respDecoder) flushPend(emit func(Event) error) error {
	d.live = -1
	for _, idx := range d.order {
		p := d.pend[idx]
		if err := emit(Event{Kind: evToolStart, Index: idx, HasIndex: true, ID: p.id, Name: p.name}); err != nil {
			return err
		}
		if p.args.Len() > 0 {
			if err := emit(Event{Kind: evToolArgs, Index: idx, HasIndex: true, Text: p.args.String()}); err != nil {
				return err
			}
		}
	}
	d.pend = nil
	d.order = nil
	return nil
}

func (d *respDecoder) end(emit func(Event) error) error {
	return d.flushPend(emit)
}

type respEncoder struct {
	w       *sseW
	opt     *Options
	id      string
	model   string
	started bool
	closed  bool
	index   int
	open    string
	text    strings.Builder
	think   strings.Builder
	thinkID string
	calls   []map[string]any
	args    []strings.Builder
	cur     int
	usage   Usage
	stop    string
	output  []any
}

func newResponsesEncoder(w *sseW, opt *Options) *respEncoder {
	return &respEncoder{w: w, opt: opt, cur: -1}
}

func (e *respEncoder) emit(ev Event) error {
	if e.closed {
		return nil
	}
	switch ev.Kind {
	case evStart:
		e.id, e.model = ev.ID, ev.Model
		e.usage.merge(ev.Usage)
	case evText:
		if ev.Text == "" {
			return nil
		}
		if err := e.begin("message"); err != nil {
			return err
		}
		e.text.WriteString(ev.Text)
		return e.event("response.output_text.delta", map[string]any{
			"type": "response.output_text.delta", "output_index": e.index, "content_index": 0, "delta": ev.Text,
		})
	case evThinkStart:
		e.thinkID = ev.ID
		return e.begin("reasoning")
	case evThink:
		if len(ev.Sealed) > 0 {
			if ev.SealedBy != "responses" {
				return nil
			}
			if err := e.ensure(); err != nil {
				return err
			}
			if err := e.endOpen(); err != nil {
				return err
			}
			var item any
			if err := json.Unmarshal(ev.Sealed, &item); err != nil {
				return err
			}
			e.output = append(e.output, item)
			return e.event("response.output_item.done", map[string]any{
				"type": "response.output_item.done", "output_index": len(e.output) - 1, "item": item,
			})
		}
		if ev.Text == "" {
			return nil
		}
		if err := e.begin("reasoning"); err != nil {
			return err
		}
		e.think.WriteString(ev.Text)
		return e.event("response.reasoning_summary_text.delta", map[string]any{
			"type": "response.reasoning_summary_text.delta", "output_index": e.index, "delta": ev.Text,
		})
	case evToolStart:
		if err := e.begin("call"); err != nil {
			return err
		}
		e.cur = len(e.calls)
		e.calls = append(e.calls, map[string]any{"type": "function_call", "call_id": callID(ev.ID), "name": ev.Name, "arguments": ""})
		e.args = append(e.args, strings.Builder{})
		return e.event("response.output_item.added", map[string]any{
			"type": "response.output_item.added", "output_index": e.index, "item": e.calls[e.cur],
		})
	case evToolArgs:
		if ev.Text == "" {
			return nil
		}
		if e.cur < 0 {
			if err := e.emit(Event{Kind: evToolStart, ID: ev.ID, Name: ev.Name}); err != nil {
				return err
			}
		}
		idx := e.cur
		if ev.HasIndex && ev.Index >= 0 && ev.Index < len(e.args) {
			idx = ev.Index
		}
		e.args[idx].WriteString(ev.Text)
		return e.event("response.function_call_arguments.delta", map[string]any{
			"type": "response.function_call_arguments.delta", "output_index": idx, "delta": ev.Text,
		})
	case evSearch:
		action := map[string]any{"type": "search", "query": ev.Text}
		var sources []any
		for _, h := range ev.Hits {
			s := map[string]any{"url": h.URL}
			if h.Title != "" {
				s["title"] = h.Title
			}
			sources = append(sources, s)
		}
		if len(sources) > 0 {
			action["sources"] = sources
		}
		return e.event("response.output_item.done", map[string]any{
			"type": "response.output_item.done", "item": map[string]any{
				"type": "web_search_call", "status": "completed",
				"action": action,
			},
		})
	case evImage:
		return e.emit(Event{Kind: evText, Text: imageFallback(ev)})
	case evUsage:
		e.usage.merge(ev.Usage)
	case evStop:
		e.stop = ev.Stop
		return e.close()
	case evError:
		e.closed = true
		return e.event("error", map[string]any{"type": "error", "error": map[string]any{"message": ev.Text}})
	}
	return nil
}

func (e *respEncoder) begin(kind string) error {
	if err := e.ensure(); err != nil {
		return err
	}
	if e.open == kind && kind != "call" {
		return nil
	}
	if err := e.endOpen(); err != nil {
		return err
	}
	e.open = kind
	e.index = len(e.output)
	switch kind {
	case "message":
		return e.event("response.output_item.added", map[string]any{
			"type": "response.output_item.added", "output_index": e.index,
			"item": map[string]any{"type": "message", "role": "assistant", "status": "in_progress", "content": []any{}},
		})
	case "reasoning":
		item := map[string]any{"type": "reasoning", "summary": []any{}}
		if e.thinkID != "" {
			item["id"] = e.thinkID
		}
		return e.event("response.output_item.added", map[string]any{
			"type": "response.output_item.added", "output_index": e.index,
			"item": item,
		})
	}
	return nil
}

func (e *respEncoder) endOpen() error {
	switch e.open {
	case "message":
		item := map[string]any{"type": "message", "role": "assistant", "status": "completed", "content": []any{
			map[string]any{"type": "output_text", "text": e.text.String()},
		}}
		e.output = append(e.output, item)
		e.text.Reset()
		if err := e.event("response.output_item.done", map[string]any{"type": "response.output_item.done", "output_index": e.index, "item": item}); err != nil {
			return err
		}
	case "reasoning":
		item := map[string]any{"type": "reasoning", "summary": []any{map[string]any{"type": "summary_text", "text": e.think.String()}}}
		if e.thinkID != "" {
			item["id"] = e.thinkID
			e.thinkID = ""
		}
		e.output = append(e.output, item)
		e.think.Reset()
		if err := e.event("response.output_item.done", map[string]any{"type": "response.output_item.done", "output_index": e.index, "item": item}); err != nil {
			return err
		}
	case "call":
		for i, call := range e.calls {
			call["arguments"] = e.args[i].String()
			e.output = append(e.output, call)
			if err := e.event("response.output_item.done", map[string]any{"type": "response.output_item.done", "output_index": i, "item": call}); err != nil {
				return err
			}
		}
		e.calls, e.args, e.cur = nil, nil, -1
	}
	e.open = ""
	return nil
}

func (e *respEncoder) ensure() error {
	if e.started {
		return nil
	}
	e.started = true
	if e.id == "" {
		e.id = "resp_" + newID()
	}
	e.model = e.opt.model(e.model)
	return e.event("response.created", map[string]any{
		"type":     "response.created",
		"response": map[string]any{"id": e.id, "object": "response", "status": "in_progress", "model": e.model, "output": []any{}},
	})
}

func (e *respEncoder) event(name string, v any) error {
	if err := e.ensure(); err != nil && name != "response.created" && name != "error" {
		return err
	}
	return e.w.send(name, v)
}

func (e *respEncoder) close() error {
	if e.closed {
		return nil
	}
	if err := e.ensure(); err != nil {
		return err
	}
	if err := e.endOpen(); err != nil {
		return err
	}
	e.closed = true
	status, reason := "completed", ""
	switch e.stop {
	case "length":
		status, reason = "incomplete", "max_output_tokens"
	case "filter":
		status, reason = "incomplete", "content_filter"
	}
	resp := map[string]any{
		"id": e.id, "object": "response", "status": status, "model": e.model,
		"output": e.output, "usage": e.usage.responses(),
	}
	if reason != "" {
		resp["incomplete_details"] = map[string]any{"reason": reason}
	}
	name := "response.completed"
	if status != "completed" {
		name = "response.incomplete"
	}
	return e.w.send(name, map[string]any{"type": name, "response": resp})
}

func (e *respEncoder) finish() error { return e.close() }
