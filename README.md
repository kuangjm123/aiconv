**English** | [简体中文](README.zh-CN.md)

# aiconv

[![Go Reference](https://pkg.go.dev/badge/github.com/kuangjm123/aiconv.svg)](https://pkg.go.dev/github.com/kuangjm123/aiconv)
[![Go Version](https://img.shields.io/github/go-mod/go-version/kuangjm123/aiconv)](https://github.com/kuangjm123/aiconv/blob/main/go.mod)
![Dependencies](https://img.shields.io/badge/dependencies-stdlib_only-success)

Convert requests, replies, and streaming events between five chat protocols. This is protocol conversion only: it does not send HTTP, choose models, or run tools.

- OpenAI Chat Completions
- OpenAI Responses
- Anthropic Messages
- Google Gemini `generateContent`
- Ollama `/api/chat` and `/api/generate`

Every conversion goes through one intermediate representation: the source protocol is decoded into a `Turn` or a `Reply`, then encoded into the target protocol. Converting among five protocols needs five codec pairs instead of twenty point-to-point paths.

## Install

```sh
go get github.com/kuangjm123/aiconv
```

The module path is `github.com/kuangjm123/aiconv`. The only dependency is the Go standard library; Go 1.26.8 or newer is required.

## Quick start

Convert an OpenAI Chat Completions request into an Anthropic Messages request:

```go
package main

import (
	"fmt"

	"github.com/kuangjm123/aiconv"
)

func main() {
	body := []byte(`{
		"model": "gpt-4.1",
		"messages": [
			{"role": "system", "content": "be brief"},
			{"role": "user", "content": "hi"}
		]
	}`)

	out, err := aiconv.ConvertRequest(aiconv.Chat, aiconv.Anthropic, body, nil)
	if err != nil {
		panic(err)
	}
	fmt.Println(string(out))
}
```

Output:

```json
{"max_tokens":16384,"messages":[{"content":[{"text":"hi","type":"text"}],"role":"user"}],"model":"gpt-4.1","stream":false,"system":"be brief"}
```

For replies, use `ConvertReply`. It accepts plain JSON as well as an already collected SSE or Ollama NDJSON body, and turns it into a single JSON reply in the target protocol:

```go
out, err := aiconv.ConvertReply(aiconv.Chat, aiconv.Anthropic, rawReply, nil)
```

> [!NOTE]
> When a request or reply is already in the target protocol, it is returned unchanged once it parses (only leading and trailing whitespace is trimmed), so fields unique to that protocol survive. `ConvertReply` is the exception for SSE/NDJSON: it collects the stream into one JSON object even when the protocols match.

## What it converts

| Capability | Cross-protocol behavior |
| --- | --- |
| Text and multi-turn chat | Supported by all five protocols |
| System prompts | Unified as `Instruction`; Chat's developer role folds into system when converted |
| Images | Supported everywhere; Ollama accepts raw base64 only |
| Files (mostly PDF) | Native slots in Anthropic, Responses, and Gemini; Chat and Ollama write a one-line placeholder by default |
| Tool calls and results | Supported everywhere; tool arguments are written as strings or objects per target |
| Parallel tool switch | Written for Chat, Responses, and Anthropic; Gemini and Ollama have no such field |
| Thinking / reasoning | Effort, budget, and thinking text are mapped per protocol; signatures only return to their source protocol |
| Web search | Chat, Responses, Anthropic, and Gemini; not available in Ollama |
| Structured output | Supported everywhere; Anthropic's `json_object` degrades to a sentence in the system prompt |
| Usage and stop reasons | Unified as `Usage` and `stop` / `length` / `tool` / `filter` |
| Streaming replies | SSE (Chat, Responses, Anthropic, Gemini) or NDJSON (Ollama) |
| Vendor errors | Recognized as `WireError`, keeping type, code, HTTP status, and original JSON |

See [DESIGN.md](DESIGN.md) for the full field mapping, usage accounting, and stop reasons.

## API

| Function | Purpose |
| --- | --- |
| `ConvertRequest` | Converts a request JSON into the target protocol |
| `ConvertReply` | Converts a reply JSON / SSE / NDJSON into the target protocol and collects it into one reply |
| `ConvertStream` | Reads a source stream from an `io.Reader` and writes the target stream as it goes |
| `DecodeTurn` / `EncodeTurn` | Decodes or encodes a request through the intermediate `Turn` |
| `DecodeReply` / `EncodeReply` | Decodes or encodes a reply through the intermediate `Reply` |
| `Parse` | Parses a protocol name, case-insensitively, with common aliases |

Protocol constants: `Chat`, `Responses`, `Anthropic`, `Gemini`, `Ollama`.

Aliases: `openai`, `openai-chat`, `chat-completions`, `chat.completions`, `openai-responses`, `messages`, `claude`, `google`, `ollama-chat`.

### Options

A zero-value `Options` encodes each protocol in its usual shape.

| Option | Default | Purpose |
| --- | --- | --- |
| `Model` | Keep original | Replaces the model name when encoding across protocols; not applied to same-protocol passthrough |
| `RejectTemperature` | `false` | Drops `temperature` and `top_p` |
| `Media` | `MediaPlaceholder` | Writes a placeholder for a file the target cannot carry; `MediaError` returns `RepresentError` instead |
| `OllamaGenerate` | `false` | Writes Ollama's `/api/generate` shape (`prompt` / `response`) instead of `/api/chat` |
| `AnthropicReplayThinking` | `false` | Writes unsigned thinking blocks into Anthropic request history; dropped by default, for endpoints such as DeepSeek that need replay |

### Errors

- `WireError`: a vendor error object, not a reply. It keeps `Type`, `Code`, `Status`, and the original `Said` JSON.
- `RepresentError`: the target protocol has no slot for a part and the caller used `MediaError` to forbid a placeholder.

## Streaming

```go
func handle(w http.ResponseWriter, r *http.Request) {
	// Authentication headers and request body construction omitted
	upstream, err := http.Post(upstreamURL, "application/json", r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer upstream.Body.Close()

	w.Header().Set("Content-Type", "text/event-stream")
	if err := aiconv.ConvertStream(aiconv.Chat, aiconv.Anthropic, upstream.Body, w, nil); err != nil {
		log.Printf("convert stream: %v", err)
	}
}
```

`aiconv` does not send the HTTP request above; it only rewrites the Chat stream in `upstream.Body` into an Anthropic stream.

- Chat, Responses, Anthropic, and Gemini streams are SSE; Ollama uses NDJSON.
- Gemini's `stream` flag lives in the URL, not in the request body.
- Same-protocol streams are copied through with `io.Copy` without parsing.
- An error before any content is written returns an error and writes no bytes.
- An error after content has been written is written out in the target shape, and the error is returned too.
- A reply that ends without the model saying anything is returned as an empty-reply error.

## Intermediate representation

Use the lower-level API when you need to change fields or do custom processing:

```go
turn, err := aiconv.DecodeTurn(aiconv.Chat, body)
if err != nil {
	return err
}

turn.Model = "claude-sonnet-4-5"
turn.Temperature = nil // some upstreams reject temperature when thinking is on

out, err := aiconv.EncodeTurn(aiconv.Anthropic, turn, nil)
```

- A request is a `Turn`: model, stream flag, `Instruction`s, `Message`s, tools, tool choice, sampling parameters, reasoning, output format, and the web search switch.
- A reply is a `Reply`: `Part`s, stop reason, and `Usage`.
- A conversation consists only of `user` and `assistant` `Message`s; `system` and `developer` are `Instruction`s.
- `Part` kinds: `text`, `image`, `file`, `tool_call`, `tool_result`, `thinking`, `search`.
- `Usage.Input` excludes cache, `Output` includes reasoning, and `Prompt()` returns the prompt total.

Note: `EncodeTurn` / `EncodeReply` always rebuild the body. Use the same-protocol passthrough of `ConvertRequest` / `ConvertReply` when unknown fields must be preserved.

## What gets lost across protocols

Fields with no slot in the intermediate representation are omitted from the target protocol. This is a deliberate trade-off, not an error. Common cases:

- Usage: prompt totals in Chat, Responses, and Gemini include cache reads and writes, while Anthropic's `input_tokens` does not. The one-hour and five-minute cache split merges after passing through a protocol that cannot carry it. Gemini has no cache-write field.
- Reasoning: effort is never turned into a fabricated token budget; when Anthropic has only an effort, it writes `output_config.effort`. Anthropic has no field for `json_object`, so it becomes a "return a JSON object" sentence in the system prompt.
- Roles: Chat's developer role folds into system when converted; a Responses developer item after the first assistant becomes a `<system-reminder>` in a user message.
- Tools: Anthropic tool IDs are encoded reversibly as `mp_<base64url>`; invalid Gemini function names get an `_x_` prefix. Ollama cannot force a specific tool.
- Signatures and sealed content: Anthropic thinking signatures, Gemini `thoughtSignature`, Anthropic `redacted_thinking`, and Responses `encrypted_content` are only written back by their source protocol.
- Files: Chat and Ollama have no file slot, so files become an `[attachment <type>]` note by default; an image in the current turn is always an error if the target has no image slot.
- Errors: vendor error `type` / `code` / HTTP status are preserved where possible and flattened when the target has no matching field.

See [DESIGN.md](DESIGN.md) for the complete list.

## Development

```sh
go test ./...
go vet ./...
gofmt -l .
```

`live_test.go` is skipped by default; it only calls upstream and saves samples when the environment variables for that protocol are set:

| Protocol | Environment variables |
| --- | --- |
| Chat | `AICONV_CHAT_URL`, `AICONV_CHAT_KEY`, `AICONV_CHAT_MODEL` |
| Responses | `AICONV_RESPONSES_URL`, `AICONV_RESPONSES_KEY`, `AICONV_RESPONSES_MODEL` |
| Anthropic | `AICONV_ANTHROPIC_URL`, `AICONV_ANTHROPIC_KEY`, `AICONV_ANTHROPIC_MODEL` |
| Gemini | `AICONV_GEMINI_URL`, `AICONV_GEMINI_KEY`, `AICONV_GEMINI_MODEL` |
| Ollama | `AICONV_OLLAMA_URL`, `AICONV_OLLAMA_MODEL` (no key needed) |

When no URL is set, each protocol's default endpoint is used. Keys also fall back to `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, and `GEMINI_API_KEY` / `GOOGLE_API_KEY`. Ollama needs no key, but `AICONV_OLLAMA_URL` or `AICONV_OLLAMA_MODEL` must be set explicitly for it to run.

## Documentation

- [DESIGN.md](DESIGN.md): field mapping, role folding, tool repair, usage accounting, stop reasons, and streaming details.
- [stream-events.md](stream-events.md): how each protocol's stream becomes intermediate events.
- [stream-update.md](stream-update.md): streaming implementation notes and known gaps.
