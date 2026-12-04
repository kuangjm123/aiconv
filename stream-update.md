# 流式转换更新

这次把流式解码对齐到 `stream-events.md` 里写的字段表，让流式回复经过 `Event` 之后和收成 `Reply` 是同一份内容。中间表示（`Turn` / `Reply`）、事件种类、用量和停止原因口径都没变。

## 框架

- `stream.go`：`streamDec` 增加可选的 `end`。流结束或 Chat 的 `data: [DONE]` 时调用，让解码器把还搁着的事件补发完。`collector` 和 `partEvent` 保留正文上的 `Signature`，Gemini 打在正文上的 `thoughtSignature` 不再在流里丢失。`Event` 增加 `Estimated`，只在 Anthropic 的空 `thinking_delta` 带进度时使用。

## Chat（chat.go）

- 正文里字面出现的 `<think>…</think>` 收成思考事件。标签被拆到两个 chunk 时，尾部几个字符先留在解码器里，确认是标签再改发；流结束时没确认的部分按正文发出。
- `delta.extra_content.google.thought == true` 时，`delta.content` 发成思考，不是正文。
- 两个工具调用的增量按 `index` 交错到达时，后一个调用先攒在解码器里，到 `finish_reason`、流结束或 `[DONE]` 再按顺序补发 `tool_start` 和整段 `tool_args`。编码器看到的一直是排好序的单个调用。

## Anthropic（anthropic.go）

- `content_block_start` 里已经带上的内容不再丢：text 块的 `text` 直接发正文；thinking 块的 `thinking` 和 `signature` 在 `think_start` 之后发出；tool_use 的 `input` 是非空对象时紧接着发一条完整 `tool_args`，这个块后面的 `input_json_delta` 丢掉。
- `server_tool_use` 块的后续增量跳过。
- `thinking_delta` 只有 `estimated_tokens` 没有文本时，通过 `Event.Estimated` 传下去，Anthropic 编码器原样写回；收成 `Reply` 时忽略。

## Responses（responses.go）

- 推理项的 item id 放在 `think_start` 的 `ID` 上，编码回 Responses 时还原。
- 上一次函数调用的参数还没发完，下一次的 `output_item.added` 和参数增量按 `output_index` 先搁下，轮到它再发。`function_call_arguments.done` 里的完整参数只在增量没给全时补上。
- `output_item.done` 里带 `encrypted_content` 的推理项收成密封事件（`Sealed` 是整个 item，`SealedBy` 是 `responses`），只有 Responses 编码器写回；网页搜索改在 `done` 时发出，`Hits` 来自 `action.sources`。
- 输出里有函数调用时，结束原因从 `stop` 升为 `tool`，转到 Chat 时写出 `finish_reason: tool_calls`。
- `response.failed` 和 `type: error` 只发错误事件，不再补发 `stop`。

## Gemini（gemini.go）

- 一行可以包在 Code Assist 的 `response` 信封里，解码前先拆出来；写出去时不包。
- `functionCall` 名字上的 `default_api:` 前缀去掉。输出里有函数调用且 `finishReason` 是 `STOP` 时，结束原因升为 `tool`。
- `executableCode` 和 `codeExecutionResult` 转成一段 markdown 正文。
- `groundingMetadata` 只在第一次出现时发一个搜索事件，查询是 `webSearchQueries` 用 `; ` 接起来，结果页来自 `groundingChunks`。
- 正文 part 上的 `thoughtSignature` 随流保留，写回 Gemini 时还原；工具调用上的签名照旧。

## 编码器

- 密封内容只写回原协议：Anthropic 编码器只写 `SealedBy: anthropic` 的块，Responses 编码器只写 `SealedBy: responses` 的项，跨协议时丢弃而不是把另一家协议的原文写进去。
- Responses 编码器把网页搜索的来源写进 `action.sources`；Gemini 编码器把正文事件上的签名写回 part 的 `thoughtSignature`。

## 没改的

请求侧（`Turn`）、完整回复侧（`Reply`）、用量和停止原因的口径、同协议流的字节拷贝、Ollama 的 NDJSON。网关层的 `holdWriter`、保活和 advisor 不属于协议转换，没有引入。Anthropic 的 `safeguard_results` 和 `stop_details` 在 `Reply` 里没有位置，仍不收。

行为测试在 `stream_flow_test.go`，按协议转化流程逐段走：单块进 Anthropic 的事件序列、同协议拷贝、流收成回复、`<think>` 拆分、交错工具调用、整块 `input`、Responses 的三种收尾、Gemini 信封和签名、密封不外泄。

## 对齐 design_docs 的补充

- `Event` 和 `Part` 增加 `SignedBy`。Anthropic 只写自己来源的 thinking 签名，Gemini 只写自己来源的 `thoughtSignature`，Chat 工具调用只写 Gemini 来源的 `extra_content.google`。
- Anthropic `tool_use` 没有参数时，编码器在关闭块前补 `input_json_delta: "{}"`。thinking 块的 `content_block_start` 总是带 `thinking: ""` 和 `signature: ""`，签名由后面的 `signature_delta` 补。
- Anthropic 的 `server_tool_use` 增量会攒成查询，`web_search_tool_result` 收成 `KSearch`；编码器把 `KSearch` 写成 `server_tool_use` 加 `web_search_tool_result` 两个块。
- Gemini 编码器把 `KSearch` 写成 candidate 的 `groundingMetadata`，不再写成正文。解码器也读取非流式回复里的 `groundingMetadata`。
- `MALFORMED_FUNCTION_CALL` / `UNEXPECTED_TOOL_CALL` 的 `finishMessage` 里如果有 `call:default_api:…`，恢复成工具事件。
- `KError` 携带 `Code`、`Status` 和原始 `Said`；Anthropic 的 `safeguard_results` / `stop_details` 同时出现在 `Reply` 和 `Event` 上，只由 Anthropic 编码器写回。
