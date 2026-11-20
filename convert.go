package aiconv

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// ConvertRequest rewrites a JSON request from one protocol into another.
// A request already in the target protocol is returned unchanged after it parses.
func ConvertRequest(from, to Protocol, body []byte, opt *Options) ([]byte, error) {
	fp, tp, err := pair(from, to)
	if err != nil {
		return nil, err
	}
	body = bytes.TrimSpace(body)
	turn, err := decodeTurn(fp, body)
	if err != nil {
		return nil, err
	}
	if fp == tp {
		return append([]byte(nil), body...), nil
	}
	return encodeTurn(tp, turn, opt)
}

// ConvertReply rewrites one complete reply into the target protocol's JSON.
// body is that JSON object, an SSE stream, or Ollama NDJSON.
// A JSON reply already in the target protocol is returned unchanged.
// An SSE or NDJSON body is collected into one JSON object even when the
// protocols match. A vendor error object is returned as an error.
func ConvertReply(from, to Protocol, body []byte, opt *Options) ([]byte, error) {
	fp, tp, err := pair(from, to)
	if err != nil {
		return nil, err
	}
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		return nil, fmt.Errorf("aiconv: empty reply")
	}
	if err := rejectWireError(fp, body); err != nil {
		return nil, err
	}
	if fp == tp && !streamShaped(fp, body) {
		if !json.Valid(body) {
			return nil, fmt.Errorf("aiconv: invalid reply: expected a JSON object or an event stream")
		}
		return append([]byte(nil), body...), nil
	}
	reply, err := readReply(fp, body)
	if err != nil {
		return nil, err
	}
	return encodeReply(tp, reply, opt)
}

// DecodeTurn parses a request into the intermediate form.
func DecodeTurn(from Protocol, body []byte) (Turn, error) {
	p, err := canonical(from)
	if err != nil {
		return Turn{}, err
	}
	return decodeTurn(p, bytes.TrimSpace(body))
}

// EncodeTurn writes a turn in the target protocol.
// This always rebuilds the body, including when the turn was decoded from
// that same protocol. ConvertRequest returns the original bytes instead.
func EncodeTurn(to Protocol, turn Turn, opt *Options) ([]byte, error) {
	p, err := canonical(to)
	if err != nil {
		return nil, err
	}
	return encodeTurn(p, turn, opt)
}

// DecodeReply parses one JSON reply, or collects an SSE or NDJSON reply.
func DecodeReply(from Protocol, body []byte) (Reply, error) {
	p, err := canonical(from)
	if err != nil {
		return Reply{}, err
	}
	body = bytes.TrimSpace(body)
	if err := rejectWireError(p, body); err != nil {
		return Reply{}, err
	}
	return readReply(p, body)
}

// EncodeReply writes a reply in the target protocol.
func EncodeReply(to Protocol, reply Reply, opt *Options) ([]byte, error) {
	p, err := canonical(to)
	if err != nil {
		return nil, err
	}
	return encodeReply(p, reply, opt)
}

func pair(from, to Protocol) (Protocol, Protocol, error) {
	fp, err := canonical(from)
	if err != nil {
		return "", "", err
	}
	tp, err := canonical(to)
	if err != nil {
		return "", "", err
	}
	return fp, tp, nil
}

func decodeTurn(p Protocol, body []byte) (Turn, error) {
	if len(body) == 0 {
		return Turn{}, fmt.Errorf("aiconv: empty request")
	}
	var turn Turn
	var err error
	switch p {
	case Chat:
		turn, err = decodeChatTurn(body)
	case Responses:
		turn, err = decodeResponsesTurn(body)
	case Anthropic:
		turn, err = decodeAnthropicTurn(body)
	case Gemini:
		turn, err = decodeGeminiTurn(body)
	case Ollama:
		turn, err = decodeOllamaTurn(body)
	default:
		err = fmt.Errorf("aiconv: unknown protocol %q", p)
	}
	if err != nil {
		return Turn{}, err
	}
	turn.Messages = joinSplitCalls(turn.Messages)
	fillCallIDs(turn.Messages)
	return turn, nil
}

func fillCallIDs(ms []Message) {
	for i := range ms {
		for j := range ms[i].Parts {
			p := &ms[i].Parts[j]
			if p.Kind == ToolCall && strings.TrimSpace(p.ID) == "" {
				p.ID = fmt.Sprintf("call_%d_%d", i, j)
			}
		}
	}
}

func encodeTurn(p Protocol, turn Turn, opt *Options) ([]byte, error) {
	turn = prepareTurn(turn, opt)
	switch p {
	case Chat:
		return encodeChatTurn(turn, opt)
	case Responses:
		return encodeResponsesTurn(turn, opt)
	case Anthropic:
		return encodeAnthropicTurn(turn, opt)
	case Gemini:
		return encodeGeminiTurn(turn, opt)
	case Ollama:
		return encodeOllamaTurn(turn, opt)
	default:
		return nil, fmt.Errorf("aiconv: unknown protocol %q", p)
	}
}

func readReply(p Protocol, body []byte) (Reply, error) {
	if len(body) == 0 {
		return Reply{}, fmt.Errorf("aiconv: empty reply")
	}
	if streamShaped(p, body) {
		return collectReply(p, body)
	}
	if !json.Valid(body) {
		return Reply{}, fmt.Errorf("aiconv: invalid reply: expected a JSON object or an event stream")
	}
	var reply Reply
	var err error
	switch p {
	case Chat:
		reply, err = decodeChatReply(body)
	case Responses:
		reply, err = decodeResponsesReply(body)
	case Anthropic:
		reply, err = decodeAnthropicReply(body)
	case Gemini:
		reply, err = decodeGeminiReply(body)
	case Ollama:
		reply, err = decodeOllamaReply(body)
	default:
		err = fmt.Errorf("aiconv: unknown protocol %q", p)
	}
	if err != nil {
		return Reply{}, err
	}
	reply.Stop = withToolStop(reply.Stop, reply.Parts)
	return reply, nil
}

func encodeReply(p Protocol, reply Reply, opt *Options) ([]byte, error) {
	reply = prepareReply(reply, opt)
	switch p {
	case Chat:
		return encodeChatReply(reply, opt)
	case Responses:
		return encodeResponsesReply(reply, opt)
	case Anthropic:
		return encodeAnthropicReply(reply, opt)
	case Gemini:
		return encodeGeminiReply(reply, opt)
	case Ollama:
		return encodeOllamaReply(reply, opt)
	default:
		return nil, fmt.Errorf("aiconv: unknown protocol %q", p)
	}
}

func rejectWireError(p Protocol, body []byte) error {
	if streamShaped(p, body) || len(body) == 0 || body[0] != '{' {
		return nil
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(body, &doc) != nil {
		return nil
	}
	switch p {
	case Anthropic:
		if s, _ := asString(doc["type"]); s == "error" {
			return wireMessage(p, doc["error"])
		}
	case Chat, Responses, Gemini:
		if !blank(doc["error"]) && blank(doc["choices"]) && blank(doc["output"]) && blank(doc["candidates"]) {
			return wireMessage(p, doc["error"])
		}
	case Ollama:
		if s, ok := asString(doc["error"]); ok && blank(doc["message"]) && blank(doc["response"]) {
			return &WireError{Protocol: p, Message: s}
		}
	}
	return nil
}

func wireMessage(p Protocol, raw json.RawMessage) error {
	if s, ok := asString(raw); ok {
		return &WireError{Protocol: p, Message: s}
	}
	var e struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Status  string `json:"status"`
	}
	_ = json.Unmarshal(raw, &e)
	msg := e.Message
	if msg == "" {
		msg = string(raw)
		if len(msg) > 240 {
			msg = msg[:240]
		}
	}
	typ := e.Type
	if typ == "" {
		typ = e.Status
	}
	return &WireError{Protocol: p, Type: typ, Message: msg}
}
