# 协议转换

`aiconv` 把一次对话请求或一条助手回复解码成同一种中间表示，再编码成目标协议。五种协议互转都只经过这一跳：

- OpenAI Chat Completions
- OpenAI Responses
- Anthropic Messages
- Google Gemini `generateContent`
- Ollama `/api/chat`，以及可选的 `/api/generate`

这个包不发送 HTTP，不路由，不执行工具，不处理 embeddings、图像生成、Realtime、Claude bridge、缓存标记、厂商专有的推理回放，也不包 Code Assist 信封。

同一协议且能解析的请求去掉首尾空白后原样返回。`Options.Model` 不作用在这条直通路径上。换协议时，中间表示没有位置的字段被丢掉。

## 中间表示

一次请求是 `Turn`。一条回复是 `Reply`。对话只由 `user` 和 `assistant` 两种 `Message` 组成。`system` 和 `developer` 是 `Instruction`，不是消息。

`Part` 的种类：

| Kind | 含义 |
| --- | --- |
| `text` | 普通文本 |
| `image` | 图片。`Data` 是不带 `data:` 前缀的 base64，`URL` 是远程地址，`Detail` 是清晰度 |
| `file` | 图片以外的文件，主要是 PDF |
| `tool_call` | 工具调用。`Args` 是 JSON 对象 |
| `tool_result` | 工具结果，放在 user 消息上。`CallID` 指向调用，`Images` 是结果里的图片 |
| `thinking` | 思考文本。`Signature` 是 Gemini 的 thought signature。`Sealed` 是原协议封住的原始 JSON |
| `search` | 已经发生的网页搜索，`Hits` 是结果页 |

`Tool` 是可调用的函数：名字、说明、JSON Schema、是否 strict。

`Reasoning` 表示这次请求要不要思考：`On`、`Off`、力度 `Effort`（`none`、`minimal`、`low`、`medium`、`high`、`xhigh`、`max`）、可选的 token `Budget`。力度不会被换成一个编造的预算。

`Format` 是 `json_object` 或 `json_schema`。空表示普通文本。

`Usage` 把缓存从提示里拆出来：

- `Input` 不含 `CacheRead` 和 `CacheWrite`
- `Output` 含 `Reasoning`
- `Prompt()` 等于 `Input + CacheRead + CacheWrite`，这是 Chat、Responses 和 Gemini 报告的提示总量
- `CacheWrite1h` 是 Anthropic 一小时缓存；其余缓存写记在 `CacheWrite`，回写 Anthropic 时差额记成五分钟缓存

`Reply.Stop` 只有 `stop`、`length`、`tool`、`filter`。回复里有工具调用时，`stop` 和空值升为 `tool`。`length` 和 `filter` 不升。

解码之后，相邻且前一条含工具调用的 assistant 消息会并成一条。缺调用 ID 的工具调用补成 `call_<消息序号>_<片段序号>`。Ollama 在解码时已经按自己的消息序号填过的 ID 不会被覆盖。

## 角色

| 来源 | 进中间表示 |
| --- | --- |
| Chat 的 `system`、`developer` | 同名 `Instruction`，顺序保留 |
| Responses 的 `instructions` | 一条 `system` |
| Responses 输入里的 `developer` 消息 | `developer`，夹在 system 和 developer 之间的相对位置不保留 |
| Anthropic、Gemini 的系统文本 | 一条 `system`。多段用空行拼起来 |
| Ollama 的 `system` 消息，以及 generate 的 `system` | `system`。generate 的 `prompt` 是一条 user 文本 |

编码：

- Chat 把每条 instruction 写成对应角色的消息。
- Responses 把所有 `system` 文本用换行拼进 `instructions`。`developer` 仍是输入里的 developer 项。请求写 `store: false`。
- Anthropic 和 Gemini 把全部 instruction 用空行拼成一条系统文本。
- Ollama 把每条 instruction 写成 `role: system`。`developer` 不再可辨。

工具结果在 Chat 和 Ollama 里是 `role: tool` 的消息。结果上的图片不能放进 tool 消息：正文里加一句说明，图片跟在后面的 user 消息里。Anthropic 把 `tool_result` 放在同一条 user 消息的其它块之前。

## 工具

`ToolChoice` 是空、`auto`、`none`、`required`，或 `name:<工具名>`。空和 `auto` 不写选择字段。

| 选择 | Chat / Responses | Anthropic | Gemini | Ollama |
| --- | --- | --- | --- | --- |
| `none` | `"none"`，同时不写工具 | `{"type":"none"}` | `NONE` | 不写工具。Ollama 没有 none |
| `required` | `"required"` | `any` | `ANY` | 仍然只声明工具，不能强制 |
| `name:X` | 函数名 | `tool` + 名字 | `ANY` 加允许的函数名 | 不能点名 |

`Parallel == false` 写成 Chat 的 `parallel_tool_calls: false`，以及 Anthropic 的 `disable_parallel_tool_use`。

网页搜索在选择为 `none` 时不写。其它情况下：Chat 写 `web_search_options`，Responses 写 `web_search`，Anthropic 写 `web_search_20250305`，Gemini 写 `googleSearch`。

工具参数在线上是字符串还是对象，按目标协议来：Chat 和 Responses 用字符串，Anthropic、Gemini、Ollama 用对象。Anthropic 的调用 ID 收成 `[A-Za-z0-9_-]`。Gemini 的函数响应需要名字；对不上调用时用 `tool`。

Chat 里形如 `googleSearch`、`url_context` 的工具会进 Gemini 的原样工具袋，所以 Chat 转到 Gemini 时还能带上。同协议直通不经过这步，原始字节保持不动。

## 推理

接受的来源包括 Chat / Responses 的 `reasoning_effort`，以及 `reasoning.effort`、`output_config.effort`、`thinking.budget_tokens`。`none` 表示关闭。

| 目标 | 写法 |
| --- | --- |
| Chat | 力度写 `reasoning_effort`。只有预算、没有力度时写 `thinking.budget_tokens` |
| Responses | `reasoning.effort`。有力度或只要求打开时带 `summary: auto`。关闭写 `effort: none` |
| Anthropic | 关闭写 `thinking.type: disabled`。有预算写 `type: enabled` 和 `budget_tokens`，预算不小于 `max_tokens` 时收成 `max_tokens - 1`。只有力度时写 `output_config.effort`，不编造预算。思考打开时不写 `temperature` 和 `top_p` |
| Gemini | 力度写成小写 `thinkingLevel`，`xhigh` 和 `max` 收成 `high`，并 `includeThoughts: true`。没有力度才写 `thinkingBudget`。关闭是预算 0 且不返回思考 |
| Ollama | `think` 为 `false`、力度字符串或 `true` |

Anthropic 没给 `max_tokens` 时写成 4096，因为这个接口要求该字段。

思考文本：Chat 用 `reasoning_content`，Responses 用 reasoning 项，Anthropic 用 thinking 块，Gemini 用带 `thought` 的 part，Ollama 用 `thinking`。

密封内容只由原协议写回：Anthropic 的 `redacted_thinking`，Responses 带 `encrypted_content` 的 reasoning。其它编码器保留明文思考（如果有），丢掉封条。Gemini 的 `thoughtSignature` 在 Gemini part 和 Chat 工具调用的 `extra_content.google.thought_signature` 之间往返，其它协议丢掉签名、保留思考文本。没有签名的 Anthropic thinking 仍会写出文本。

## 媒体

五种协议都能带图。Ollama 只要裸 base64。只有 URL 的图片，在 `MediaError` 时返回 `RepresentError`，否则写成一行占位说明。

文件：Anthropic 的 PDF base64 是 document，URL 是 document url。Responses 的 PDF data 是 `input_file`。Gemini 用 `inlineData` 或 `fileData`。Chat 和 Ollama 没有文件位，默认写成 `[attachment <类型>]` 或带 URL 的同一句式；`MediaError` 则失败。占位文本按片段顺序拼进正文。

当前轮的图片如果目标没有图片位，一律失败。这五种协议对内联图片都有位置。

Gemini 的蛇形 `inline_data` 在解码前会转成驼峰。参数、schema 内部不再递归改写。

## 结构化输出

| 协议 | `json_object` | `json_schema` |
| --- | --- | --- |
| Chat | `response_format` | `response_format`，含 name、schema、strict |
| Responses | `text.format` | `text.format` |
| Anthropic | 不写。不塞进系统提示 | `output_config.format` |
| Gemini | `responseMimeType: application/json` | 同上，再加 `responseJsonSchema` |
| Ollama | `format: "json"` | `format` 为 schema 对象 |

## 用量

解码：

- Chat、Responses：提示总量含缓存读和缓存写，所以 `Input = 总量 - 缓存读 - 缓存写`。缓存读还接受 `prompt_cache_hit_tokens`、顶层 `cached_tokens`、`num_cached_tokens`，以及 Anthropic 那套字段名。`cache_write_tokens` 进 `CacheWrite`。
- Anthropic：`input_tokens` 直接是 `Input`。`cache_creation` 拆出一小时和五分钟；一小时记在 `CacheWrite1h`。
- Gemini：`promptTokenCount` 含缓存内容。没有缓存写字段，`CacheWrite` 解码为 0，写过的缓存留在提示总量里，回不去。
- Ollama：`prompt_eval_count` 是提示总量，`eval_count` 是输出。没有缓存拆分。

编码时 Chat 的 `prompt_tokens_details` 同时写 `cached_tokens` 和 `cache_write_tokens`。Responses 写在 `input_tokens_details`。Gemini 的 `candidatesTokenCount` 是 `Output - Reasoning`，`thoughtsTokenCount` 另计，`cachedContentTokenCount` 只在大于 0 时写。经 Chat 再编码回 Anthropic 时，一小时拆分已经不在线上，全部记成五分钟缓存。Anthropic 到 Anthropic 保留 `ephemeral_1h_input_tokens`。

## 停止原因

| 中间值 | Chat | Anthropic | Gemini | Ollama | Responses |
| --- | --- | --- | --- | --- | --- |
| `stop` | `stop` | `end_turn` | `STOP` | `stop` | 完成且无 incomplete |
| `length` | `length` | `max_tokens` | `MAX_TOKENS` | `length` | `incomplete` + `max_output_tokens` |
| `tool` | `tool_calls` | `tool_use` | `STOP` | `stop` | 由回复里的工具调用升上来 |
| `filter` | `content_filter` | `refusal` | `SAFETY` | `stop` | `content_filter` 或 `refusal` |

解码时 Chat 的 `function_call` 和 `sensitive` 也认。Anthropic 的 `model_context_window_exceeded` 是 `length`。Gemini 的空、`STOP`、`FINISH_REASON_UNSPECIFIED`、`OTHER` 是 `stop`；`MALFORMED_FUNCTION_CALL` 和 `UNEXPECTED_TOOL_CALL` 也是 `stop`；其余安全类原因是 `filter`。Responses 在 incomplete 或 failed 时才看原因，其它情况先是 `stop`，再按工具调用升级。

## 采样和其它请求字段

`Turn` 上有 `MaxTokens`、`Temperature`、`TopP`、`TopK`、`Stop`、`Seed`、`FrequencyPenalty`、`PresencePenalty`。目标没有的字段就不写。`RejectTemperature` 去掉温度和 top_p。

Chat 读 `max_tokens` 或 `max_completion_tokens`，写出 `max_tokens`。Responses 写 `max_output_tokens`。Ollama 放进 `options.num_predict`。Gemini 放进 `generationConfig.maxOutputTokens`。

`ServiceTier` 写给 Chat 和 Responses。Anthropic 只在 `priority` 或 `fast` 时写 `speed: "fast"`。`CacheKey` 写 Chat 和 Responses 的 `prompt_cache_key`。

流式 Chat 请求附加 `stream_options.include_usage`。Gemini 请求体不写 `stream`。

## 只在本协议回放

`Native` 里的袋子只由对应编码器写出：

- Responses：`include`、客户端 metadata、去掉 format 之后的 `text` 对象
- Anthropic：`metadata`
- Gemini：`imageConfig`；本包不重建的 `generationConfig` 键；`urlContext`、`codeExecution`、`googleMaps` 这类工具。`googleSearch` 走 `WebSearch`，不进这个袋子
- Ollama：`num_ctx` 以及其它不是采样字段的 runner 选项

## 流

`ConvertStream` 把源流解码成中间事件，再编码成目标流。同协议是 `io.Copy`。

事件：`start`、`text`、`think_start`、`think`、`tool_start`、`tool_args`、`image`、`search`、`usage`、`stop`、`error`。

Chat、Anthropic、Responses 会把工具参数的增量写出去。Gemini 把一个 `functionCall` 攒到下一次事件或结束。Ollama 立刻写出文本和思考增量；工具调用和 token 计数只出现在最后的 `done` 行，该行的 `content` 为空，避免把已经流过的文本再写一遍。Gemini 的流是增量片段，不是累积快照。

工具参数交错到达时（Chat 按 `index`、Responses 按 `output_index`），解码器把后一个调用先搁下，到前一个发完、流结束或 `[DONE]` 再按顺序补发，所以编码器看到的一直是排好序的单个调用。Anthropic 编码把参数增量加到当前打开的工具块。Chat 里包在 `<think>` 标签里的正文收成思考；`extra_content.google.thought` 标记的 content 也是思考。Gemini 打在正文上的 `thoughtSignature` 随流保留，写回 Gemini 时还原。密封的推理（Anthropic 的 `redacted_thinking`、Responses 的 `encrypted_content`）只由原协议的编码器写回，跨协议时丢掉。Gemini 的流可以包在 Code Assist 的 `response` 信封里；写出去时不包。

错误在任何内容之前：不写，返回错误。错误在已经说出内容之后：按目标形状写出，并且返回错误。空回复是错误。

## 错误

`WireError` 是厂商错误对象，前缀 `aiconv:`。`RepresentError` 是目标没有位置、且调用方要求不要用占位文本代替。

## 和网关实现的差别

行为对照来自 magpie 网关里已经在用的翻译：用量口径、停止原因、工具参数的字符串和对象、Ollama 的 NDJSON、Gemini 的驼峰、密封思考和 thought signature。

Ollama 在这里是一等协议。它直接解码成 `Turn`，而不是先变成 Chat 再转一次。`/api/generate` 只在 `Options.OllamaGenerate` 时作为目标形状；解码 generate 正文时，它是一条系统说明加一条 user。

## 包内文件

`protocol.go` 是协议名。`ir.go` 是中间表示。`convert.go` 是请求和回复的总入口。`chat.go`、`responses.go`、`anthropic.go`、`gemini.go`、`ollama.go` 各管一种线上形状。`stream.go` 是流。`usage.go` 和 `stop.go` 是口径。`media.go` 是图片和 data URL。`options.go` 是选项和两类错误。
