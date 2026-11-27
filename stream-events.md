# 流式回复的中间事件

一次翻译过的流式回复，不把上游的 SSE 原样交给客户端，也不先收成另一种协议的 JSON。上游每一行 `data:` 先收成内部的 `Event`，再由客户端协议的编码器写成它自己的 SSE。

`Event` 只描述回复流。请求正文走的是另一份结构 `Request`（`internal/gateway/ir.go`），由 `readChat`、`readResponses`、`readAnthropic`、`parseGemini` 读入。本文只写回复这一侧。

源码：

| 做什么 | 哪里 |
| --- | --- |
| `Event`、`EventKind`、`Usage` | `internal/gateway/ir.go` |
| 按上游协议选解码器 | `decoder`（`internal/gateway/gateway.go`） |
| Chat Completions → `Event` | `chatDecoder.decode`（`internal/gateway/chat.go`） |
| Responses → `Event` | `responsesDecoder.decode`（`internal/gateway/responses.go`） |
| Anthropic Messages → `Event` | `anthropicDecoder.decode`、`decodeAnthropic`（`internal/gateway/anthropic.go`） |
| Gemini / Code Assist → `Event` | `codeAssistDecoder.decode`（`internal/gateway/codeassist.go`） |
| `Event` → 客户端 SSE | `chatEncoder`、`responsesEncoder`、`anthropicEncoder`、`geminiEncoder` |
| 读一行、解码、编码、flush | `streamTranslated`（`internal/gateway/continuation.go`） |

## 流程

客户端要流时，`translate` 进入 `streamTranslated`。上游一律按流去问。每来一行 `data:`：

```text
上游 SSE 的一行 data
        │  decoder(上游协议).decode
        ▼
零个或多个 Event
        │  encoder(客户端协议).event
        ▼
零条或多条客户端 SSE
        │  sseWriter 写出并 flush
        ▼
holdWriter：正文出现之前先握住，出现之后立刻送给客户端
```

一行可以变成零个事件（`ping`、空增量、已经处理过的重复块），也可以变成多个（Gemini 的一个 function call 同时发出 `KToolStart` 和 `KToolArgs`）。一个 `Event` 也可以变成客户端的多条 SSE：Anthropic 的第一段正文要先写 `content_block_start`，再写 `text_delta`。

流结束时编码器的 `finish` 用沿途攒下的 `collector` 补结尾（Anthropic 的 `message_delta` / `message_stop`，Chat 的 `finish_reason` 和 `data: [DONE]`）。`KStart` 和 `KUsage` 上的 token 数在编码前记入这次请求的用量。

## Event

```go
type Event struct {
    Kind             EventKind
    Status           int             // KError：上游 HTTP 状态，知道时才有
    Text             string
    ID               string
    Name             string
    MsgID            string          // KStart：这条回复的 id
    Model            string          // KStart：上游说应答的模型
    Stop             string          // KStop：stop | length | tool | filter
    Code             string          // KError：上游的错误码
    RequestID        string
    Usage            Usage           // KStart、KUsage
    Hits             []Hit           // KSearch
    SafeguardResults json.RawMessage // KUsage：Anthropic 的 safeguard_results
    StopDetails      json.RawMessage // KUsage：Anthropic 的 stop_details
    Estimated        *int            // KThink：thinking_delta 的 estimated_tokens
    Wait             time.Duration   // KError：上游说的 Retry-After
    Said             json.RawMessage // KError：上游原始 {"error":…}
}
```

`Kind` 决定哪些字段有意义：

| Kind | 用到的字段 | 含义 |
| --- | --- | --- |
| `KStart` | `MsgID` `Model` `Usage` | 回复开始。`Usage` 只带当时已经知道的输入 token |
| `KText` | `Text` | 给用户看的正文增量 |
| `KThink` | `Text` `Estimated` | 推理增量。`Estimated` 只在 Anthropic 的空 `thinking_delta` 带进度时有 |
| `KThinkStart` | `ID` | 一块新的推理开始。Responses 把上游 item id 放在 `ID` |
| `KSig` | `Text` `Name` | 推理签名。Anthropic 的 `Name` 是 `anthropic` |
| `KTextSig` | `Text` | Gemini 打在正文上的 thought signature |
| `KSealed` | `Text` `Name` `ID` | 上游封好的整段推理，原文放在 `Text`。`Name` 是 `anthropic` 或 `responses` |
| `KToolStart` | `ID` `Name` | 一次工具调用开始 |
| `KToolArgs` | `Text` | 参数 JSON 的一段，或 Gemini 一次给全的整段 |
| `KSearch` | `Text` `Hits` | 模型自己跑的网页搜索。`Text` 是查询 |
| `KImage` | `Name` `Text` | 模型画出的图。`Name` 是 media type，`Text` 是 base64 |
| `KStop` | `Stop` | 结束原因，只有 `stop`、`length`、`tool`、`filter` 四种 |
| `KUsage` | `Usage`，Anthropic 还有 `SafeguardResults` `StopDetails` | 这一段的 token 计数 |
| `KError` | `Text` `Code` `Status` `Said` `Wait` | 上游在流里报的错 |
| `KAlive` | 无 | 保活，不是上游字段译出来的 |
| `KAdvice` | `ID` `Text` `Code` | magpie 自己替模型跑的 advisor，不是上游 SSE 译出来的 |

`Usage` 里解码器会填的计数：

| 字段 | 从哪来 |
| --- | --- |
| `Input` `Output` | 各协议的输入 / 输出 token |
| `CacheRead` `CacheWrite` | 缓存读、缓存写 |
| `CacheWrite1h` | Anthropic `cache_creation.ephemeral_1h_input_tokens` |
| `Reasoning` | 输出 token 里属于推理的部分（Anthropic 的 `thinking_tokens`，Gemini 的 `thoughtsTokenCount`） |

`Stop` 是四种协议共用的结束原因，各家原文先收成这四个词：

| 中间值 | Chat `finish_reason` | Anthropic `stop_reason` | Responses | Gemini `finishReason` |
| --- | --- | --- | --- | --- |
| `stop` | `stop` 以及其它未单列的值 | `end_turn` 以及其它未单列的值 | `completed` 且没有工具调用 | `STOP`、`FINISH_REASON_UNSPECIFIED`、`OTHER` |
| `length` | `length` | `max_tokens`、`model_context_window_exceeded` | `incomplete` | `MAX_TOKENS` |
| `tool` | `tool_calls`、`function_call` | `tool_use`，以及中转站原样传来的 `tool_calls`、`function_call` | 输出里有 `function_call` | 有工具调用时，把本来的 `stop` 改成 `tool` |
| `filter` | `content_filter`、智谱的 `sensitive` | `refusal`、`content_filter` | `incomplete_details.reason` 为 `content_filter` | `SAFETY`、`RECITATION`、`BLOCKLIST` 等其余值 |

## 各协议怎么收成 Event

解码器看的是这一行 JSON 里的字段。下面每一格是「这个字段出现，就 `emit` 这样一条 `Event`」。空增量多数直接丢掉。

### Chat Completions

`chatDecoder.decode`。一条 chunk 里 `choices` 只认第一个 choice。

| 上游字段 | Event |
| --- | --- |
| 这一流的第一块：`id`、`model`；若 `usage.prompt_tokens > 0` 则带上输入侧计数 | `KStart` |
| `delta.content` 里的正文 | `KText` |
| `delta.reasoning_content`，没有则 `delta.reasoning`；Mistral 把思考放在 content 数组里时，思考部分也走这里 | `KThink` |
| `delta.extra_content.google.thought == true` 时的 `delta.content` | `KThink`，不作为正文 |
| `delta.tool_calls[].id`、`function.name` | `KToolStart`。Gemini 签过名的调用，签名编进 `ID` |
| `delta.tool_calls[].function.arguments` | `KToolArgs`，`Text` 是这段参数原文 |
| `finish_reason` | 先结束当前文本或工具，再 `KStop` |
| `usage`（有 prompt、completion、deferred 或 credit） | `KUsage` |
| `error.message` | `KError` |
| `data: [DONE]` | 不产生新类型。把先前按 index 搁下的工具调用按顺序补发完 |

正文若以 `<think>` 开头，解码器先把标签前面几个字留在自己身上，确认是思考标签后改发 `KThink`，闭合标签之后的字再发 `KText`。这是解码器自己的状态，不是 `Event` 的字段。两个工具调用的片段互相穿插时，后一个先按 index 攒着，到 `finish_reason` 或 `[DONE]` 再整段发出 `KToolStart` 和 `KToolArgs`。

### Anthropic Messages

`decodeAnthropic`。`ping` 和未知 `type` 不产生事件。`server_tool_use` 的后续增量被跳过。

| 上游字段 | Event |
| --- | --- |
| `message_start` 的 `message.id`、`message.model`、`message.usage` | `KStart` |
| `content_block_start`，`type: text`，且 `text` 非空 | `KText` |
| `content_block_start`，`type: thinking` | 先 `KThinkStart`；有 `thinking` 再 `KThink`；有 `signature` 再 `KSig`（`Name` 为 `anthropic`） |
| `content_block_start`，`type: redacted_thinking` | `KSealed`，`Name` 为 `anthropic`，`Text` 是整块 `content_block` |
| `content_block_start`，`type: tool_use` | `KToolStart`，`ID` 是 `id`，`Name` 是 `name`。若 `input` 已经是非空对象，紧接着一条 `KToolArgs`，后面的 `input_json_delta` 丢掉 |
| `content_block_delta`，`type: text_delta` 的 `text` | `KText` |
| `content_block_delta`，`type: thinking_delta` 的 `thinking`、`estimated_tokens` | `KThink` |
| `content_block_delta`，`type: signature_delta` 的 `signature` | `KSig`，`Name` 为 `anthropic` |
| `content_block_delta`，`type: input_json_delta` 的 `partial_json` | `KToolArgs` |
| `message_delta` 的 `delta.stop_reason` | `KStop` |
| `message_delta` 的 `usage`，以及 `safeguard_results`、`stop_details` | `KUsage` |
| `type: error` 的 `error.message` | `KError` |

`content_block_stop` 本身不产生事件。块的边界靠下一个不同类型的事件，以及编码器自己记住「当前开着哪一块」。

### Responses

`responsesDecoder.decode`。

| 上游字段 | Event |
| --- | --- |
| 第一条 `response.created` 的 `response.id`、`response.model` | `KStart`。同名事件再来不再发 |
| `response.output_text.delta` 的 `delta` | `KText` |
| `response.reasoning_summary_text.delta` 或 `response.reasoning_text.delta` 的 `delta` | `KThink` |
| `response.output_item.added`，`item.type: reasoning` | `KThinkStart`，`ID` 是 item id |
| `response.output_item.added`，`item.type: function_call` | `KToolStart`，`ID` 是 `call_id`，`Name` 是 `name`。下一次调用的参数若在上一次还没发完时到达，先按 item 搁下，轮到它再发 |
| `response.function_call_arguments.delta` 的 `delta` | `KToolArgs` |
| `response.output_item.done`，推理项带 `encrypted_content` | `KSealed`，`Name` 为 `responses`，`Text` 是整个 `item` |
| `response.output_item.done`，`type: web_search_call` | `KSearch`，`Text` 是 `action.query`，`Hits` 来自 `action.sources` |
| `response.completed` | 先把还搁着的工具调用发完，再 `KStop`（有工具调用则为 `tool`），然后 `KUsage`（`response.usage`） |
| `response.incomplete` | `KStop` 为 `length`；`incomplete_details.reason` 为 `content_filter` 时为 `filter`。然后 `KUsage` |
| `response.failed`，或 `type: error` | `KError`，不再发 `KStop` |

`response.in_progress`、`response.output_item.added` 里除推理和函数调用以外的项、参数的 `.done`，不单独变成事件。`.done` 里的完整 `arguments` 只用来补上增量没给全的那一段。

### Gemini

`codeAssistDecoder.decode`。Code Assist 的一行包在 `response` 里，普通 Gemini 流的一行就是 chunk 本身，两种都读。这一流的第一块发 `KStart`（`responseId`、`modelVersion`，以及当时已经有的输入 token）。

一个 `candidates[].content.parts[]` 按它的字段收成：

| part 上的字段 | Event |
| --- | --- |
| `functionCall` | `KToolStart` 然后 `KToolArgs`。参数一次给全；没有参数时 `KToolArgs` 的 `Text` 是 `{}`。`thoughtSignature` 编进 `KToolStart.ID`。名字上的 `default_api:` 前缀去掉 |
| `thought: true` | 有 `text` 则 `KThink`；有 `thoughtSignature` 则 `KSig` |
| `inlineData.data` | `KImage`，`Name` 是 `mimeType`，`Text` 是 base64 |
| `executableCode` 或 `codeExecutionResult` | 转成一段 markdown 后当作 `KText` |
| `text`，或只有 `thoughtSignature` | `KText`；签名紧跟着一条 `KTextSig` |
| `groundingMetadata`（只取第一次） | `KSearch`。查询是 `webSearchQueries` 用 `; ` 接起来 |
| `finishReason` | `KStop`。若正文里写出了 `call:default_api:工具名{…}` 而没有 `functionCall`，先补 `KToolStart` 和 `KToolArgs` |
| 已结束且带 `usageMetadata` | `KUsage`。`Input` 是 `promptTokenCount - cachedContentTokenCount`，`Output` 是 `candidatesTokenCount + thoughtsTokenCount`，`Reasoning` 是 `thoughtsTokenCount` |
| 顶层 `error.message` | `KError` |

`functionCall` 在 Gemini 里不是参数一段段来。一次 part 同时产生调用开始和整段参数，所以客户端看到的工具参数不是按上游碎片对齐的。

## 一条块走完的例子

DeepSeek 的一块 Chat，客户端是 Claude Code：

```text
data: {"id":"chatcmpl-1","model":"deepseek-v4","choices":[{"delta":{"content":"你"}}]}
```

`chatDecoder` 这是第一块，先发：

```text
Event{Kind: KStart, MsgID: "chatcmpl-1", Model: "deepseek-v4"}
Event{Kind: KText, Text: "你"}
```

`anthropicEncoder` 把 `KStart` 写成一条 `message_start`。`KText` 是正文的第一段，所以写成两条：`content_block_start`（`type: text`）和 `content_block_delta`（`text_delta`，`text` 为 `你`）。`sseWriter` 每条写出后 flush。若这时还没有任何正文被判定为「已经说了」，字节先留在 `holdWriter`，下一块真正的正文放行后再一起送出。
